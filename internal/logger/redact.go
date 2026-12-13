package logger

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"regexp"
)

var (
	awsAccessKeyPattern = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
	awsSecretKeyPattern = regexp.MustCompile(`(?i)(aws_secret_access_key|secret_key|secret)\s*[:=]\s*["']?([A-Za-z0-9/+=]{40})["']?`)
	bearerTokenPattern  = regexp.MustCompile(`(?i)Bearer\s+([a-zA-Z0-9_\-\.~\+\/\\]+=*)`)
	sqlPasswordPattern  = regexp.MustCompile(`(?i)identified\s+by\s+'([^']+)'`)

	// Network device configuration secrets (Cisco IOS/NX-OS, Arista EOS,
	// Junos). The value may be preceded by an encryption type ("7", "sha512")
	// and may be quoted, as Junos prints it.
	nwSecretValue = `(?:(?:\d{1,2}|sha512|sha256|md5|scrypt)\s+)?("[^"]*"|\S+)`
	// nwKeywordSecretPattern matches secrets introduced by a keyword that is
	// specific enough to be recognised anywhere on a line.
	nwKeywordSecretPattern = regexp.MustCompile(`(?i)\b(?:` +
		`enable\s+(?:secret|password)(?:\s+level\s+\d+)?` +
		`|username\s+\S+(?:\s+(?:privilege|role)\s+\S+)*\s+(?:secret|password)` +
		`|(?:tacacs|radius)-server\s+key` +
		`|key-string` +
		`|authentication-key` +
		`|pre-shared-key(?:\s+(?:ascii-text|hexadecimal))?` +
		`|encrypted-password` +
		`|neighbor\s+\S+\s+password` +
		`|message-digest-key\s+\d+\s+md5` +
		`|snmp-server\s+community` +
		`)\s+` + nwSecretValue)
	// nwBareSecretPattern matches the generic sub-mode forms (" password 7 …"
	// under a line, " key 7 …" under a server) only when they make up the
	// whole row (or the command portion after a recognized prompt), so prose
	// mentioning a password is left alone. Values shorter than four characters
	// are key IDs ("key 1"), not secrets.
	nwBareSecretPattern = regexp.MustCompile(`(?i)^\s*(?:password|secret|key)\s+(?:(?:\d{1,2}|sha512|sha256|md5|scrypt)\s+)?("[^"]{4,}"|\S{4,})\s*;?\s*$`)
)

// maxPEMBlockLines bounds how many rows one PEM private key may redact. The
// largest keys in practice (RSA 16384) stay under 200 lines.
const maxPEMBlockLines = 512

func redactSubmatch(line []byte, re *regexp.Regexp, group int, placeholder []byte) []byte {
	return re.ReplaceAllFunc(line, func(match []byte) []byte {
		idx := re.FindSubmatchIndex(match)
		if len(idx) > 2*group+1 && idx[2*group] >= 0 {
			start, end := idx[2*group], idx[2*group+1]
			out := make([]byte, 0, len(match)-(end-start)+len(placeholder))
			out = append(out, match[:start]...)
			out = append(out, placeholder...)
			out = append(out, match[end:]...)
			return out
		}
		return match
	})
}

// redactor masks credentials in committed rows. It is stateful because a PEM
// private key spans many rows between its BEGIN and END markers.
type redactor struct {
	inPEMBlock bool
	pemLines   int // rows redacted in the current PEM block
}

// beginPEM enters a PEM block.
func (r *redactor) beginPEM() {
	r.inPEMBlock = true
	r.pemLines = 0
}

// looksLikePEMBody reports whether line can belong to a PEM block: a
// base64 row, an encryption header of the legacy format, or a blank row.
// Anything with a space in it, or anything that reads as a prompt, cannot —
// which is how a block whose END line never arrived (head -2 key.pem, an
// interrupted cat) is recognised as over instead of redacting every row for
// the rest of the session.
func looksLikePEMBody(line []byte) bool {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return true
	}
	if bytes.HasPrefix(trimmed, []byte("Proc-Type: ")) || bytes.HasPrefix(trimmed, []byte("DEK-Info: ")) {
		return true
	}
	if bytes.ContainsAny(trimmed, " \t") {
		return false
	}
	_, _, ok := SplitAnyPrompt(trimmed)
	return !ok
}

// redact returns line with any credentials it contains replaced by
// placeholders.
func (r *redactor) redact(line []byte) []byte {
	// Stateful PEM Block redaction
	if beginIdx := bytes.Index(line, []byte("-----BEGIN")); beginIdx >= 0 && bytes.Contains(line[beginIdx:], []byte("PRIVATE KEY-----")) {
		rest := line[beginIdx:]
		if endIdx := bytes.Index(rest, []byte("-----END")); endIdx >= 0 && bytes.Contains(rest[endIdx:], []byte("PRIVATE KEY-----")) {
			r.inPEMBlock = false
			return []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")
		}
		r.beginPEM()
		return []byte("[PEM PRIVATE KEY BLOCK STARTED - REDACTED]")
	}
	if r.inPEMBlock {
		if bytes.Contains(line, []byte("-----END")) && bytes.Contains(line, []byte("PRIVATE KEY-----")) {
			r.inPEMBlock = false
			return []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")
		}
		r.pemLines++
		if r.pemLines <= maxPEMBlockLines && looksLikePEMBody(line) {
			return []byte("[PEM PRIVATE KEY DATA - REDACTED]")
		}
		// The block ended without its END line; this row is ordinary output.
		r.inPEMBlock = false
	}

	// Each rule is gated on the keywords it needs. Placeholders inserted by an
	// earlier rule (e.g. [AWS_SECRET_KEY_REDACTED]) are visible to later
	// rules, so the keyword set is rescanned whenever a rule changes the line.
	return r.applyRules(line, true)
}

// redactUnanchored applies only the non-anchored rules (every rule except the
// whole-line nwBareSecretPattern pass) to a slice emitted mid-row by
// lineStreamRedactor.
func (r *redactor) redactUnanchored(line []byte) []byte {
	return r.applyRules(line, false)
}

func (r *redactor) applyRules(line []byte, includeAnchored bool) []byte {
	kw := scanRedactKeywords(line)
	if kw == 0 {
		return line
	}
	for _, rule := range redactRules {
		if rule.anchored && !includeAnchored {
			continue
		}
		if kw&rule.gate == 0 {
			continue
		}
		next := rule.apply(line)
		if !bytes.Equal(next, line) {
			kw = scanRedactKeywords(next)
		}
		line = next
	}
	return line
}

// redactRule is one regex pass with the keywords that every match of it must
// contain (any one of gate's bits).
type redactRule struct {
	gate     uint8
	anchored bool
	pattern  *regexp.Regexp
	apply    func(line []byte) []byte
}

// unanchoredPatterns lists the compiled regexes for every non-anchored
// redaction rule, shared by streaming overflow straddle protection and tests.
var unanchoredPatterns = []*regexp.Regexp{
	awsAccessKeyPattern,
	awsSecretKeyPattern,
	bearerTokenPattern,
	sqlPasswordPattern,
	nwKeywordSecretPattern,
}

// redactRules run in order; the order is part of the output contract.
var redactRules = []redactRule{
	{gate: kwAKIA, pattern: awsAccessKeyPattern, apply: func(l []byte) []byte {
		return awsAccessKeyPattern.ReplaceAll(l, []byte("[AWS_ACCESS_KEY_REDACTED]"))
	}},
	{gate: kwSecret, pattern: awsSecretKeyPattern, apply: func(l []byte) []byte {
		return redactSubmatch(l, awsSecretKeyPattern, 2, []byte("[AWS_SECRET_KEY_REDACTED]"))
	}},
	{gate: kwBearer, pattern: bearerTokenPattern, apply: func(l []byte) []byte {
		return redactSubmatch(l, bearerTokenPattern, 1, []byte("[TOKEN_REDACTED]"))
	}},
	{gate: kwIdentified, pattern: sqlPasswordPattern, apply: func(l []byte) []byte {
		return redactSubmatch(l, sqlPasswordPattern, 1, []byte("[PASSWORD_REDACTED]"))
	}},
	{gate: kwSecret | kwPassword | kwKey | kwCommunity, pattern: nwKeywordSecretPattern, apply: func(l []byte) []byte {
		return redactSubmatch(l, nwKeywordSecretPattern, 1, []byte("[SECRET_REDACTED]"))
	}},
	{gate: kwSecret | kwPassword | kwKey, anchored: true, pattern: nwBareSecretPattern, apply: redactBareSecret},
}

// redactBareSecret applies nwBareSecretPattern to line as a whole, or to the
// command portion after a recognized prompt while keeping the prompt intact.
func redactBareSecret(line []byte) []byte {
	if nwBareSecretPattern.Match(line) {
		return redactSubmatch(line, nwBareSecretPattern, 1, []byte("[SECRET_REDACTED]"))
	}
	if prompt, cmd, ok := SplitAnyPrompt(line); ok && nwBareSecretPattern.Match(cmd) {
		masked := redactSubmatch(cmd, nwBareSecretPattern, 1, []byte("[SECRET_REDACTED]"))
		out := make([]byte, 0, len(prompt)+len(masked))
		out = append(out, prompt...)
		out = append(out, masked...)
		return out
	}
	return line
}

// RedactText masks credentials in a whole log text, line by line, the same
// way redaction does while a session is recorded. It is used for log content
// that leaves the machine, such as webhook notifications.
func RedactText(text []byte) []byte {
	var r redactor
	out := make([]byte, 0, len(text))
	for line := range bytes.Lines(text) {
		body, hasNewline := bytes.CutSuffix(line, []byte("\n"))
		out = append(out, r.redact(body)...)
		if hasNewline {
			out = append(out, '\n')
		}
	}
	return out
}

// RedactTo copies src to dst line by line with credentials masked, like
// RedactText, without holding the whole text or an arbitrarily long line in
// memory.
func RedactTo(dst io.Writer, src io.Reader) error {
	var r redactor
	var sr *lineStreamRedactor
	br := bufio.NewReader(src)
	streaming := false
	for {
		chunk, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if sr == nil {
				sr = newLineStreamRedactor(&r)
			}
			if !streaming {
				sr.beginRow()
				streaming = true
			}
			if werr := sr.write(dst, chunk); werr != nil {
				sr.resetForNewRow()
				return werr
			}
			continue
		}
		if streaming {
			body, hasNewline := bytes.CutSuffix(chunk, []byte("\n"))
			if len(body) > 0 {
				if werr := sr.write(dst, body); werr != nil {
					sr.resetForNewRow()
					return werr
				}
			}
			if werr := sr.end(dst); werr != nil {
				return werr
			}
			if hasNewline {
				if _, werr := dst.Write(newline); werr != nil {
					return werr
				}
			}
			streaming = false
		} else if len(chunk) > 0 {
			body, hasNewline := bytes.CutSuffix(chunk, []byte("\n"))
			out := r.redact(body)
			if _, werr := dst.Write(out); werr != nil {
				return werr
			}
			if hasNewline {
				if _, werr := dst.Write(newline); werr != nil {
					return werr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
