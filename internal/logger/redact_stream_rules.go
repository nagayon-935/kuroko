package logger

import (
	"bytes"
	"io"
	"regexp"
)

const (
	nwKeywordCore = `(?:` +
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
		`)`

	nwTypePrefix = `(?:(?:\d{1,2}|sha512|sha256|md5|scrypt)\s+)`

	nwKeywordIncomplete = `(?:` +
		`enable(?:\s+(?:secret|password)\s+level)?` +
		`|username(?:\s+\S+(?:\s+(?:privilege|role)\s+\S+)*(?:\s+(?:privilege|role))?)?` +
		`|(?:tacacs|radius)-server` +
		`|neighbor(?:\s+\S+)?` +
		`|message-digest-key(?:\s+\d+)?` +
		`|snmp-server` +
		`)`
)

var (
	pendingKeywordRe = regexp.MustCompile(`(?i)(?:` +
		`(?:aws_secret_access_key|secret_key|secret)(?:\s*[:=])?` +
		`|bearer` +
		`|identified(?:\s+by)?` +
		`|\b` + nwKeywordIncomplete +
		`|\b` + nwKeywordCore + `(?:\s+(?:\d{1,2}|sha512|sha256|md5|scrypt))?` +
		`)\s+$`)

	openSQLQuoteRe  = regexp.MustCompile(`(?i)identified\s+by\s+'([^']*)$`)
	openNWQuoteRe   = regexp.MustCompile(`(?i)\b` + nwKeywordCore + `\s+` + nwTypePrefix + `?"[^"]*$`)
	openNWSecretRe  = regexp.MustCompile(`(?i)\b` + nwKeywordCore + `\s+` + nwTypePrefix + `?("[^"]*$|\S*$)`)
	openAWSSecretRe = regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_key|secret)\s*[:=]\s*(["']?)(\S*)$`)
	openBearerRe    = regexp.MustCompile(`(?i)bearer\s+(\S*)$`)
	openBareCmdRe   = regexp.MustCompile(`(?i)^\s*(?:password|secret|key)\s+` + nwTypePrefix + `?("[^"]*"?\s*;?\s*$|\S+\s*;?\s*$|$)`)
	awsSecretHeadRe = regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_key|secret)\s*[:=]\s*["']?[A-Za-z0-9/+=]*$`)
)

func (s *lineStreamRedactor) feedPEM(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	find := func(marker []byte, minOff int) int {
		if minOff < s.pemTailLen {
			var seam [pemTailCap * 2]byte
			n := copy(seam[:], s.pemTail[:s.pemTailLen])
			n += copy(seam[n:], chunk[:min(len(chunk), pemTailCap)])
			if idx := bytes.Index(seam[minOff:n], marker); idx >= 0 {
				return minOff + idx
			}
		}
		chunkStart := max(0, minOff-s.pemTailLen)
		if chunkStart < len(chunk) {
			if idx := bytes.Index(chunk[chunkStart:], marker); idx >= 0 {
				return s.pemTailLen + chunkStart + idx
			}
		}
		return -1
	}

	if s.pemInherited && !s.pemSawBegin {
		if !s.pemInhBegin {
			if b := find(pemBeginMarker, 0); b >= 0 {
				s.pemInhBegin = true
				if find(pemPrivKeyMarker, b+len(pemBeginMarker)) >= 0 {
					s.pemSawBegin = true
					s.pemInherited = false
					s.pemSawEnd = false
					s.pemEnded = false
					if e := find(pemEndMarker, b+len(pemBeginMarker)); e >= 0 {
						s.pemSawEnd = true
						s.pemEnded = find(pemPrivKeyMarker, e+len(pemEndMarker)) >= 0
					}
				}
			}
		} else if find(pemPrivKeyMarker, 0) >= 0 {
			s.pemSawBegin = true
			s.pemInherited = false
			s.pemSawEnd = false
			s.pemEnded = false
			if e := find(pemEndMarker, 0); e >= 0 {
				s.pemSawEnd = true
				s.pemEnded = find(pemPrivKeyMarker, e+len(pemEndMarker)) >= 0
			}
		}
		if s.pemInherited {
			if !s.pemSawEnd {
				s.pemSawEnd = find(pemEndMarker, 0) >= 0
			}
			if !s.pemHadPriv {
				s.pemHadPriv = find(pemPrivKeyMarker, 0) >= 0
			}
		}
	} else if s.pemSawBegin {
		if !s.pemSawEnd {
			if e := find(pemEndMarker, 0); e >= 0 {
				s.pemSawEnd = true
				s.pemEnded = find(pemPrivKeyMarker, e+len(pemEndMarker)) >= 0
			}
		} else if !s.pemEnded {
			s.pemEnded = find(pemPrivKeyMarker, 0) >= 0
		}
	}

	if len(chunk) >= pemTailCap {
		s.pemTailLen = copy(s.pemTail[:], chunk[len(chunk)-pemTailCap:])
	} else {
		if drop := s.pemTailLen + len(chunk) - pemTailCap; drop > 0 {
			s.pemTailLen = copy(s.pemTail[:], s.pemTail[drop:s.pemTailLen])
		}
		s.pemTailLen += copy(s.pemTail[s.pemTailLen:], chunk)
	}
}

func (s *lineStreamRedactor) finishPEM(out io.Writer) error {
	if s.pemSawBegin {
		if s.pemEnded {
			s.r.inPEMBlock = false
			_, err := out.Write(pemEndedPlaceholder)
			return err
		}
		s.r.beginPEM()
		_, err := out.Write(pemStartedPlaceholder)
		return err
	}
	if s.pemSawEnd && s.pemHadPriv {
		s.r.inPEMBlock = false
		_, err := out.Write(pemEndedPlaceholder)
		return err
	}
	s.r.pemLines++
	if s.r.pemLines > maxPEMBlockLines {
		s.r.inPEMBlock = false
	}
	_, err := out.Write(pemDataPlaceholder)
	return err
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// scanStreamKeywords reports whether b contains any redaction keyword,
// multi-word NW prefix starter, PEM BEGIN marker, or non-ASCII byte.
func scanStreamKeywords(b []byte) bool {
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 0x80 {
			return true
		}
		switch c {
		case 'A':
			if hasPrefixFold(b[i:], "AKIA", true) {
				return true
			}
		case 'S', 's':
			if hasPrefixFold(b[i:], "secret", false) || hasPrefixFold(b[i:], "snmp-server", false) {
				return true
			}
		case 'B', 'b':
			if hasPrefixFold(b[i:], "bearer", false) {
				return true
			}
		case 'I', 'i':
			if hasPrefixFold(b[i:], "identified", false) {
				return true
			}
		case 'P', 'p':
			if hasPrefixFold(b[i:], "password", false) {
				return true
			}
		case 'K', 'k':
			if hasPrefixFold(b[i:], "key", false) {
				return true
			}
		case 'C', 'c':
			if hasPrefixFold(b[i:], "community", false) {
				return true
			}
		case 'E', 'e':
			if hasPrefixFold(b[i:], "enable", false) {
				return true
			}
		case 'U', 'u':
			if hasPrefixFold(b[i:], "username", false) {
				return true
			}
		case 'T', 't':
			if hasPrefixFold(b[i:], "tacacs-server", false) {
				return true
			}
		case 'R', 'r':
			if hasPrefixFold(b[i:], "radius-server", false) {
				return true
			}
		case 'N', 'n':
			if hasPrefixFold(b[i:], "neighbor", false) {
				return true
			}
		case '-':
			if hasPrefixFold(b[i:], "-----BEGIN", true) {
				return true
			}
		}
	}
	return false
}

func findOpenSecret(carry []byte, anchored, allowPrompt bool) (openSecret, bool) {
	kw := scanRedactKeywords(carry)
	if kw == 0 {
		return openSecret{}, false
	}
	var best openSecret
	found := false
	consider := func(cand openSecret) {
		if !found || cand.valueStart < best.valueStart {
			best = cand
			found = true
		}
	}

	if anchored && kw&(kwSecret|kwPassword|kwKey) != 0 {
		offset := 0
		cmd := carry
		if allowPrompt {
			if prompt, c, ok := SplitAnyPrompt(carry); ok {
				offset = len(prompt)
				cmd = c
			}
		}
		if loc := openBareCmdRe.FindSubmatchIndex(cmd); loc != nil && loc[2] >= 0 {
			val := cmd[loc[2]:]
			trimmed := bytes.TrimRight(val, " \t\r\n\f;")
			shortClosed := false
			if len(trimmed) < len(val) {
				if len(trimmed) > 0 && trimmed[0] == '"' {
					// An unclosed quote can still be completed later (its
					// trailing blanks then belong to the value), so only a
					// closed short quoted value is treated as finished.
					shortClosed = len(trimmed) >= 2 && trimmed[len(trimmed)-1] == '"' && len(trimmed) < 6
				} else {
					shortClosed = len(trimmed) < 4
				}
			}
			if !shortClosed {
				consider(openSecret{
					keywordStart: offset + loc[0],
					valueStart:   offset + loc[2],
					placeholder:  []byte("[SECRET_REDACTED]"),
					discardRow:   true,
				})
			}
		}
	}

	if kw&kwIdentified != 0 && bytes.IndexByte(carry, '\'') >= 0 {
		if loc := openSQLQuoteRe.FindSubmatchIndex(carry); loc != nil && loc[2] >= 0 {
			consider(openSecret{
				keywordStart: loc[0],
				valueStart:   loc[2],
				placeholder:  []byte("[PASSWORD_REDACTED]"),
				stopQuote:    '\'',
			})
		}
	}
	if kw&(kwSecret|kwPassword|kwKey|kwCommunity) != 0 {
		if loc := openNWSecretRe.FindSubmatchIndex(carry); loc != nil && loc[2] >= 0 {
			vs := loc[2]
			if vs < len(carry) && carry[vs] == '"' {
				consider(openSecret{
					keywordStart:     loc[0],
					valueStart:       vs,
					placeholder:      []byte("[SECRET_REDACTED]"),
					stopQuote:        '"',
					consumeStopQuote: true,
				})
			} else {
				consider(openSecret{
					keywordStart:  loc[0],
					valueStart:    vs,
					placeholder:   []byte("[SECRET_REDACTED]"),
					stopOnWS:      true,
					skipLeadingWS: vs == len(carry),
				})
			}
		}
	}
	if kw&kwSecret != 0 {
		if loc := openAWSSecretRe.FindSubmatchIndex(carry); loc != nil && loc[4] >= 0 {
			var q byte
			if loc[3] > loc[2] {
				q = carry[loc[2]]
			}
			consider(openSecret{
				keywordStart:  loc[0],
				valueStart:    loc[4],
				placeholder:   []byte("[AWS_SECRET_KEY_REDACTED]"),
				stopQuote:     q,
				stopOnWS:      true,
				skipLeadingWS: loc[4] == len(carry),
			})
		}
	}
	if kw&kwBearer != 0 {
		if loc := openBearerRe.FindSubmatchIndex(carry); loc != nil && loc[2] >= 0 {
			consider(openSecret{
				keywordStart:  loc[0],
				valueStart:    loc[2],
				placeholder:   []byte("[TOKEN_REDACTED]"),
				bearer:        true,
				skipLeadingWS: loc[2] == len(carry),
			})
		}
	}
	return best, found
}
