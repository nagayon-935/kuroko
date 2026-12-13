package logger

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	testStreamMaxCols   = 64
	testStreamChunkSize = 64
	testStreamTailBytes = 32
	testStreamMaxCarry  = 256
)

// makeUniqueSecret builds a deterministic n-byte secret value whose 8-byte
// substrings are all unique and distinct from any redaction placeholder.
func makeUniqueSecret(n int, sep string) string {
	var b strings.Builder
	b.Grow(n + 16)
	for i := 0; b.Len() < n; i++ {
		if i > 0 && sep != "" {
			b.WriteString(sep)
		}
		fmt.Fprintf(&b, "z%05xq", i)
	}
	return b.String()[:n]
}

// assertNoSecretLeak checks that out contains no 8-byte substring of secret.
func assertNoSecretLeak(t *testing.T, label string, out []byte, secret string) {
	t.Helper()
	const minLeak = 8
	if len(secret) < minLeak {
		t.Fatalf("%s: test bug: secret len %d < %d", label, len(secret), minLeak)
	}
	for i := 0; i+minLeak <= len(secret); i++ {
		sub := secret[i : i+minLeak]
		if bytes.Contains(out, []byte(sub)) {
			t.Fatalf("%s: leaked secret substring %q (at offset %d) in output %q", label, sub, i, out)
		}
	}
}

func runStreamRedactorDirect(t testing.TB, lines [][]byte, chunkSize, tailBytes, maxCarry int) []byte {
	t.Helper()
	var r redactor
	sr := newLineStreamRedactor(&r)
	sr.tailBytes = tailBytes
	sr.maxCarry = maxCarry

	var out bytes.Buffer
	for li, line := range lines {
		sr.beginRow()
		for off := 0; off < len(line); off += chunkSize {
			end := min(off+chunkSize, len(line))
			if err := sr.write(&out, line[off:end]); err != nil {
				t.Fatalf("line %d write error: %v", li, err)
			}
		}
		if err := sr.end(&out); err != nil {
			t.Fatalf("line %d end error: %v", li, err)
		}
		if li+1 < len(lines) {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

func runTerminalSpillRedacted(t testing.TB, lines [][]byte, networkMode bool, maxCols, chunkSize, tailBytes, maxCarry int) []byte {
	t.Helper()
	var out bytes.Buffer
	term := newTerminal(&out, true, networkMode)
	term.setSpillLimit(maxCols)
	term.spillChunkSize = chunkSize
	sr := term.ensureStreamRedactor()
	sr.tailBytes = tailBytes
	sr.maxCarry = maxCarry

	for _, line := range lines {
		for off := 0; off < len(line); off += chunkSize {
			end := min(off+chunkSize, len(line))
			if err := term.feed(line[off:end]); err != nil {
				t.Fatalf("terminal feed error: %v", err)
			}
		}
		if err := term.feed([]byte("\n")); err != nil {
			t.Fatalf("terminal feed LF error: %v", err)
		}
	}
	if err := term.finish(); err != nil {
		t.Fatalf("terminal finish error: %v", err)
	}
	return out.Bytes()
}

// stripCommandMetaLines removes "# kuroko:cmd:...\n" metadata lines inserted
// by terminal prompt classification so row text can be compared directly.
func stripCommandMetaLines(data []byte) []byte {
	var out bytes.Buffer
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("# kuroko:cmd:")) {
			continue
		}
		out.Write(line)
	}
	return out.Bytes()
}

// sanitizeSingleRow turns arbitrary fuzz bytes into a single printable valid
// UTF-8 row (no control bytes < 0x20) so terminal and direct streaming see the
// exact same characters.
func sanitizeSingleRow(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			data = data[1:]
			continue
		}
		data = data[size:]
		if r < 0x20 || r == 0x7f {
			out = append(out, ' ')
			continue
		}
		out = utf8.AppendRune(out, r)
	}
	return out
}

// hasLongSecretOrOpenMatch reports whether row contains any secret match (or
// unclosed / over-long secret value starting at a secret keyword) of length
// >= limit, or an inline PEM marker after column 0 (where streaming preserves
// the already-emitted safe prefix while whole-line replaces the entire row).
// promptTailOverMasks mirrors handleOverflow for an overlong network prompt:
// each overflow of a pure prompt carry cuts and keeps the anchor; the row is
// over-masked only when a later overflow finds the prompt ended inside the
// carry with a possible bare command after it. After a cut the carry grows
// from its tail in testStreamChunkSize steps until it fills again.
func promptTailOverMasks(row []byte, limit int) bool {
	pos, size := 0, limit
	s := lineStreamRedactor{tailBytes: testStreamTailBytes}
	s.canAnchor, s.canAcceptPrompt = true, true
	for {
		s.carry = row[pos : pos+size]
		if !s.couldStillAnchor() {
			return false
		}
		if !s.keepsPromptAnchor() {
			return s.promptTail
		}
		cut, splitsPending := s.overflowCut(s.carry)
		if splitsPending {
			return false
		}
		s.promptTailInMode = s.promptTailInMode || bytes.IndexByte(s.carry[:cut], '(') >= 0
		s.promptTail = true
		pos += cut
		size -= cut
		avail := len(row) - pos
		for size < limit {
			if size == avail {
				return false
			}
			size = min(size+testStreamChunkSize, avail)
		}
	}
}

func hasLongSecretOrOpenMatch(row []byte, limit int) bool {
	if beginIdx := bytes.Index(row, []byte("-----BEGIN")); beginIdx >= 0 && bytes.Contains(row[beginIdx:], []byte("PRIVATE KEY-----")) {
		return true
	}
	for _, re := range unanchoredPatterns {
		for _, m := range re.FindAllIndex(row, -1) {
			if m[1]-m[0] >= limit {
				return true
			}
			// Check whether the whitespace-free token containing the match is
			// itself >= limit (overflow over-masks the whole token).
			end := m[1]
			for end < len(row) && !isASCIIWhitespace(row[end]) {
				end++
			}
			if end-m[0] >= limit {
				return true
			}
		}
	}
	// Bare secret matches cover the whole row (or command after prompt).
	if len(row) >= limit {
		if nwBareSecretPattern.Match(row) {
			return true
		}
		if _, cmd, ok := SplitAnyPrompt(row); ok && nwBareSecretPattern.Match(cmd) {
			return true
		}
		// Unclosed secret context longer than limit can trigger overflow over-masking.
		if os, ok := findOpenSecret(row, true, true); ok && len(row)-os.keywordStart >= limit {
			return true
		}
		// An anchored bare secret whose value still looks open when the carry
		// first fills (the row prefix is held whole while it could anchor)
		// discards the rest of the row by design, even if the full row later
		// turns out not to match.
		if os, ok := findOpenSecret(row[:limit], true, true); ok && os.discardRow {
			return true
		}
		// An overlong network prompt keeps its anchor across one overflow
		// cut; a second overflow while the tail still could anchor masks the
		// rest of the row (handleOverflow's promptTail path).
		if promptTailOverMasks(row, limit) {
			return true
		}
		// Likewise, any secret context still open when a carry window of
		// limit bytes fills is replaced by its placeholder on overflow. The
		// carry can start at any earlier cut, so check every window.
		for end := limit; end <= len(row); end++ {
			if _, ok := findOpenSecret(row[end-limit:end], false, false); ok {
				return true
			}
		}
		// A keyword still waiting for its value when the carry fills forces
		// a cut between keyword and value; the rest of the row is then
		// masked by design (handleOverflow's splitsPending path).
		s := lineStreamRedactor{tailBytes: testStreamTailBytes}
		for end := limit; end <= len(row); end++ {
			if _, splitsPending := s.overflowCut(row[end-limit : end]); splitsPending {
				return true
			}
		}
	}
	return false
}

// secretValue is a secret payload and its byte span within the row; the
// uniqueness check looks for the payload everywhere outside that span.
type secretValue struct {
	value []byte
	start int
	end   int
}

// extractSecretValues returns the secret payloads and their full match bounds.
func extractSecretValues(row []byte) []secretValue {
	var secrets []secretValue
	for _, m := range awsAccessKeyPattern.FindAllIndex(row, -1) {
		secrets = append(secrets, secretValue{row[m[0]+4 : m[1]], m[0] + 4, m[1]})
	}
	for _, rule := range []struct {
		pattern *regexp.Regexp
		group   int
	}{
		{awsSecretKeyPattern, 2},
		{bearerTokenPattern, 1},
		{sqlPasswordPattern, 1},
		{nwKeywordSecretPattern, 1},
	} {
		for _, m := range rule.pattern.FindAllSubmatchIndex(row, -1) {
			value := row[m[2*rule.group]:m[2*rule.group+1]]
			secrets = append(secrets, secretValue{value, m[2*rule.group], m[2*rule.group+1]})
		}
	}
	if m := nwBareSecretPattern.FindSubmatchIndex(row); m != nil {
		secrets = append(secrets, secretValue{row[m[2]:m[3]], m[2], m[3]})
	} else if _, cmd, ok := SplitAnyPrompt(row); ok {
		if m := nwBareSecretPattern.FindSubmatchIndex(cmd); m != nil {
			offset := len(row) - len(cmd)
			secrets = append(secrets, secretValue{cmd[m[2]:m[3]], offset + m[2], offset + m[3]})
		}
	}
	return secrets
}

func isPlaceholderSubstring(value []byte) bool {
	for _, placeholder := range [][]byte{
		[]byte("[AWS_ACCESS_KEY_REDACTED]"), []byte("[AWS_SECRET_KEY_REDACTED]"),
		[]byte("[TOKEN_REDACTED]"), []byte("[PASSWORD_REDACTED]"), []byte("[SECRET_REDACTED]"),
		pemStartedPlaceholder, pemEndedPlaceholder, pemDataPlaceholder,
	} {
		if bytes.Contains(placeholder, value) {
			return true
		}
	}
	return false
}

func FuzzStreamRedactMatchesWhole(f *testing.F) {
	// Seed every case from redactCases (raw and padded past maxCols=64).
	for _, tc := range redactCases() {
		for _, line := range tc.lines {
			f.Add([]byte(line))
			f.Add([]byte(strings.Repeat("a ", 35) + line + " tail"))
		}
	}
	// Seed all specific Phase 2 cases in short (< maxCarry=256) form.
	seeds := []string{
		strings.Repeat("a ", 40) + "Authorization: Bearer abc~def_123+456/789==",
		strings.Repeat("x", 70) + " AKIAIOSFODNN7EXAMPLE tail",
		strings.Repeat("x", 80) + "AKIAIOSFODNN7EXAMPLE" + strings.Repeat("y", 40),
		strings.Repeat("a ", 40) + "secret_key=" + awsKey40 + " end",
		strings.Repeat("a ", 40) + `aws_secret_access_key: "` + awsKey40 + `" end`,
		strings.Repeat("a ", 40) + "ALTER USER u IDENTIFIED BY 'my secret with spaces';",
		strings.Repeat("a ", 35) + "it's ok IDENTIFIED BY 'my secret with spaces' end",
		strings.Repeat("a ", 40) + "enable secret 5 $1$abc$xyz tail",
		strings.Repeat("a ", 35) + "username admin privilege 15 secret 9 $9$abcdefgh end",
		"R1(config-line)#password 7 " + strings.Repeat("0123456789ABCDEF", 4),
		"R1(config-line)#password 7 " + strings.Repeat("A", 50) + " trailing",
		strings.Repeat("word ", 20) + "password 7 0822455D0A16",
		strings.Repeat("a ", 40) + "enable ſecret 0 abc",
		strings.Repeat("a ", 40) + "ſecret_key=" + awsKey40,
		strings.Repeat("a ", 40) + "tacacs-server Key 7 abcd",
		strings.Repeat("日本語 ", 25) + "Bearer tok~123",
		strings.Repeat("a", 230) + "enable secret 5 mypass",
		strings.Repeat("0", 220) + "seCret_keY=" + strings.Repeat("0", 28),
		strings.Repeat("word ", 20) + "AKIAIOSFODNN7EXAMPLE " + strings.Repeat("word ", 20) + "Bearer tok~1 " + strings.Repeat("word ", 20) + "secret_key=" + awsKey40,
		pemBegin + " " + strings.Repeat("A", 80),
		pemBegin + " " + strings.Repeat("A", 40) + " " + pemEnd,
		"-----BEGIN" + strings.Repeat("0", 260) + "PRIVATE KEY-----",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		row := sanitizeSingleRow(data)
		want := RedactText(row)
		wantLegacy := legacyRedactText(row)
		if !bytes.Equal(want, wantLegacy) {
			t.Fatalf("RedactText != legacyRedactText on %q:\n got  %q\n want %q", row, want, wantLegacy)
		}

		gotDirect := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)

		gotTermRaw := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		gotTerm := bytes.TrimSuffix(stripCommandMetaLines(gotTermRaw), []byte("\n"))

		if hasLongSecretOrOpenMatch(row, testStreamMaxCarry) {
			// For inline PEM, verify no key material after BEGIN leaks.
			if beginIdx := bytes.Index(row, []byte("-----BEGIN")); beginIdx >= 0 && bytes.Contains(row[beginIdx:], []byte("PRIVATE KEY-----")) {
				for _, pair := range []struct {
					name string
					got  []byte
				}{{"direct", gotDirect}, {"terminal", gotTerm}} {
					// The row may instead have been over-masked before the PEM
					// marker was reached (the PEM key material is dropped too).
					if len(row) >= testStreamMaxCarry && promptTailOverMasks(row, testStreamMaxCarry) &&
						bytes.HasSuffix(pair.got, []byte("[SECRET_REDACTED]")) {
						continue
					}
					if !bytes.HasSuffix(pair.got, []byte("[PEM PRIVATE KEY BLOCK STARTED - REDACTED]")) &&
						!bytes.HasSuffix(pair.got, []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")) {
						t.Fatalf("%s PEM row did not end with PEM placeholder: row=%q got=%q", pair.name, row, pair.got)
					}
				}
			}
			for _, match := range extractSecretValues(row) {
				secret := match.value
				checkLong := len(secret) >= 16 && !bytes.Contains(want, secret)
				checkUnique := !isPlaceholderSubstring(secret) && !bytes.Contains(want, secret) &&
					!bytes.Contains(row[:match.start], secret) && !bytes.Contains(row[match.end:], secret)
				if !checkLong && !checkUnique {
					continue
				}
				if bytes.Contains(gotDirect, secret) {
					t.Fatalf("lineStreamRedactor leaked secret %q on %q:\n got  %q\n want %q", secret, row, gotDirect, want)
				}
				if bytes.Contains(gotTerm, secret) {
					t.Fatalf("terminal spill leaked secret %q on %q:\n got  %q\n want %q", secret, row, gotTerm, want)
				}
			}
			return
		}

		if !bytes.Equal(gotDirect, want) {
			t.Fatalf("lineStreamRedactor mismatch on %q:\n got  %q\n want %q", row, gotDirect, want)
		}
		if !bytes.Equal(gotTerm, want) {
			t.Fatalf("terminal spill mismatch on %q:\n got  %q\n want %q", row, gotTerm, want)
		}
	})
}

func TestStreamRedactOverMaskLongSecrets(t *testing.T) {
	t.Run("Bearer with tilde longer than maxCarry", func(t *testing.T) {
		secret := makeUniqueSecret(400, "~")
		row := []byte(strings.Repeat("hdr ", 20) + "Authorization: Bearer " + secret + " trailing_ok")
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" bearer", got, secret)
			if !bytes.Contains(got, []byte("Bearer [TOKEN_REDACTED]")) {
				t.Errorf("%s: missing Bearer placeholder in %q", mode, got)
			}
			if !bytes.Contains(got, []byte("trailing_ok")) {
				t.Errorf("%s: lost trailing text after Bearer in %q", mode, got)
			}
		}
	})

	t.Run("AKIA key in long whitespace-free row and across boundaries", func(t *testing.T) {
		akia := "AKIAZ9Q8W7E6R5T4Y3U2"
		for _, padLen := range []int{55, 60, 210, 220, 221, 222, 223, 224, 240, 300} {
			row := []byte(strings.Repeat("x", padLen) + akia + strings.Repeat("y", 100))
			for _, mode := range []string{"direct", "terminal"} {
				var got []byte
				if mode == "direct" {
					got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
				} else {
					got = runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
				}
				assertNoSecretLeak(t, fmt.Sprintf("%s akia pad=%d", mode, padLen), got, akia[4:])
				if !bytes.Contains(got, []byte("[AWS_ACCESS_KEY_REDACTED]")) {
					t.Errorf("%s pad=%d: missing AKIA placeholder in %q", mode, padLen, got)
				}
			}
		}
	})

	t.Run("secret_key= longer than maxCarry", func(t *testing.T) {
		secret := makeUniqueSecret(400, "")
		row := []byte(strings.Repeat("cfg ", 20) + "secret_key=" + secret + " after_secret")
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" secret_key=", got, secret)
			if !bytes.Contains(got, []byte("secret_key=[AWS_SECRET_KEY_REDACTED]")) {
				t.Errorf("%s: missing AWS secret placeholder in %q", mode, got)
			}
			if !bytes.Contains(got, []byte("after_secret")) {
				t.Errorf("%s: lost text after secret_key in %q", mode, got)
			}
		}
	})

	t.Run("identified by with spaces longer than maxCarry", func(t *testing.T) {
		secret := makeUniqueSecret(400, " ")
		row := []byte(strings.Repeat("sql ", 20) + "ALTER USER app IDENTIFIED BY '" + secret + "'; after_sql")
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" identified by", got, secret)
			if !bytes.Contains(got, []byte("IDENTIFIED BY '[PASSWORD_REDACTED]'")) {
				t.Errorf("%s: missing SQL password placeholder in %q", mode, got)
			}
			if !bytes.Contains(got, []byte("after_sql")) {
				t.Errorf("%s: lost text after SQL password in %q", mode, got)
			}
		}
	})

	t.Run("enable secret longer than maxCarry", func(t *testing.T) {
		secret := makeUniqueSecret(400, "")
		row := []byte(strings.Repeat("nw ", 25) + "enable secret 5 " + secret + " after_enable")
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, true, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" enable secret", got, secret)
			if !bytes.Contains(got, []byte("enable secret 5 [SECRET_REDACTED]")) {
				t.Errorf("%s: missing enable secret placeholder in %q", mode, got)
			}
			if !bytes.Contains(got, []byte("after_enable")) {
				t.Errorf("%s: lost text after enable secret in %q", mode, got)
			}
		}
	})

	t.Run("prompted bare secret R1(config-line)#password 7 long", func(t *testing.T) {
		secret := makeUniqueSecret(400, "")
		row := []byte("R1(config-line)#password 7 " + secret)
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, true, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" prompted bare secret", got, secret)
			if !bytes.Contains(got, []byte("R1(config-line)#password 7 [SECRET_REDACTED]")) {
				t.Errorf("%s: missing bare secret placeholder in %q", mode, got)
			}
		}
	})

	t.Run("PEM inline in a long row", func(t *testing.T) {
		keyBody := makeUniqueSecret(400, "")
		row := []byte(strings.Repeat("prefix ", 20) + pemBegin + keyBody)
		follow := []byte("MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSi")
		endRow := []byte(pemEnd)
		after := []byte("plain_after_pem")
		lines := [][]byte{row, follow, endRow, after}

		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, lines, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, lines, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" pem inline", got, keyBody)
			if bytes.Contains(got, []byte("MIIEvAIB")) {
				t.Errorf("%s: follow-up PEM line leaked: %q", mode, got)
			}
			if !bytes.Contains(got, []byte("[PEM PRIVATE KEY BLOCK STARTED - REDACTED]")) {
				t.Errorf("%s: missing PEM STARTED placeholder: %q", mode, got)
			}
			if !bytes.Contains(got, []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")) {
				t.Errorf("%s: missing PEM ENDED placeholder: %q", mode, got)
			}
			if !bytes.Contains(got, []byte("plain_after_pem")) {
				t.Errorf("%s: text after PEM END was dropped: %q", mode, got)
			}
		}
	})

	t.Run("PEM inherited from previous rows then long row", func(t *testing.T) {
		keyBody1 := makeUniqueSecret(400, "")
		keyBody2 := makeUniqueSecret(400, "")
		lines := [][]byte{
			[]byte(pemBegin),
			[]byte(keyBody1),
			[]byte(keyBody2 + pemEnd),
			[]byte("normal_after_inherited"),
		}
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, lines, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, lines, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" pem inherited body1", got, keyBody1)
			assertNoSecretLeak(t, mode+" pem inherited body2", got, keyBody2)
			if !bytes.Contains(got, []byte("[PEM PRIVATE KEY DATA - REDACTED]")) {
				t.Errorf("%s: missing PEM DATA placeholder: %q", mode, got)
			}
			if !bytes.Contains(got, []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")) {
				t.Errorf("%s: missing PEM ENDED placeholder: %q", mode, got)
			}
			if !bytes.Contains(got, []byte("normal_after_inherited")) {
				t.Errorf("%s: text after inherited PEM END was dropped: %q", mode, got)
			}
		}
	})

	t.Run("BEGIN marker split across chunk boundary", func(t *testing.T) {
		keyBody := makeUniqueSecret(400, "")
		// Place "-----BEGIN" so it straddles the 64-byte chunk boundary (bytes 60..69),
		// and "PRIVATE KEY-----" straddles another boundary.
		prefix := strings.Repeat("p", 60)
		row := []byte(prefix + "-----BEGIN RSA PRIVATE KEY-----" + keyBody)
		for _, mode := range []string{"direct", "terminal"} {
			var got []byte
			if mode == "direct" {
				got = runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			} else {
				got = runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
			}
			assertNoSecretLeak(t, mode+" split BEGIN", got, keyBody)
			if !bytes.Contains(got, []byte("[PEM PRIVATE KEY BLOCK STARTED - REDACTED]")) {
				t.Errorf("%s: missing PEM STARTED placeholder on split BEGIN: %q", mode, got)
			}
		}
	})
}

// oldRedactTo mirrors the pre-Phase-2 ReadBytes implementation as a reference
// oracle for normal-length lines.
func oldRedactTo(dst io.Writer, src io.Reader) error {
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	_, err = dst.Write(RedactText(data))
	return err
}

func TestRedactToNormalLinesIdentical(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"no_newline":    "Authorization: Bearer tok~123",
		"near_buf_4095": strings.Repeat("a", 4080) + " Bearer tok123\n" + "second line\n",
		"near_buf_4096": strings.Repeat("a", 4081) + " Bearer tok123\n" + "second line\n",
		"near_buf_4097": strings.Repeat("a", 4082) + " Bearer tok123\n" + "second line\n",
		"prompted_bare": "Router(config-line)#password 7 0822455D0A16\nthe password is ok\n",
	}
	for name, text := range syntheticLogs() {
		cases["synth_"+name] = text
	}
	for _, tc := range redactCases() {
		cases["case_"+tc.name] = strings.Join(tc.lines, "\n") + "\n"
	}

	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			var want, got bytes.Buffer
			if err := oldRedactTo(&want, strings.NewReader(text)); err != nil {
				t.Fatalf("oldRedactTo error: %v", err)
			}
			if err := RedactTo(&got, strings.NewReader(text)); err != nil {
				t.Fatalf("RedactTo error: %v", err)
			}
			if !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Fatalf("RedactTo differed from old implementation:\n got  %q\n want %q", got.Bytes(), want.Bytes())
			}
		})
	}
}

// singleLineStreamReader produces totalBytes of newline-free data with an
// embedded secret at the start and end without allocating the full payload.
type singleLineStreamReader struct {
	prefix     []byte
	suffix     []byte
	fillN      int
	pos        int
	sampleAt   int
	sampled    bool
	duringHeap uint64
}

func (r *singleLineStreamReader) Read(p []byte) (int, error) {
	if r.sampleAt > 0 && !r.sampled && r.pos >= r.sampleAt {
		r.sampled = true
		r.duringHeap = heapInuseBytes()
	}
	total := len(r.prefix) + r.fillN + len(r.suffix)
	if r.pos >= total {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.pos < total {
		switch {
		case r.pos < len(r.prefix):
			k := copy(p[n:], r.prefix[r.pos:])
			n += k
			r.pos += k
		case r.pos < len(r.prefix)+r.fillN:
			rem := len(r.prefix) + r.fillN - r.pos
			k := min(len(p)-n, rem)
			for i := 0; i < k; i++ {
				p[n+i] = 'a'
			}
			n += k
			r.pos += k
		default:
			off := r.pos - len(r.prefix) - r.fillN
			k := copy(p[n:], r.suffix[off:])
			n += k
			r.pos += k
		}
	}
	return n, nil
}

// tailCaptureWriter keeps the first 256 and last 256 bytes written to it while
// discarding the middle so we can verify redaction of a 64 MiB line in O(1) memory.
type tailCaptureWriter struct {
	head  []byte
	tail  []byte
	total int64
}

func (w *tailCaptureWriter) Write(p []byte) (int, error) {
	const keep = 256
	w.total += int64(len(p))
	if len(w.head) < keep {
		need := min(keep-len(w.head), len(p))
		w.head = append(w.head, p[:need]...)
	}
	if len(p) >= keep {
		w.tail = append(w.tail[:0], p[len(p)-keep:]...)
	} else {
		w.tail = append(w.tail, p...)
		if len(w.tail) > keep {
			w.tail = append(w.tail[:0], w.tail[len(w.tail)-keep:]...)
		}
	}
	return len(p), nil
}

func TestRedactToBoundedMemory64MiB(t *testing.T) {
	const (
		totalBytes = 64 << 20
		maxGrowth  = 8 << 20
	)
	prefix := []byte("Authorization: Bearer head_secret_token_999 ")
	suffix := []byte(" AKIAIOSFODNN7EXAMPLE\n")
	src := &singleLineStreamReader{
		prefix:   prefix,
		suffix:   suffix,
		fillN:    totalBytes - len(prefix) - len(suffix),
		sampleAt: 48 << 20,
	}
	var dst tailCaptureWriter

	base := heapInuseBytes()
	if err := RedactTo(&dst, src); err != nil {
		t.Fatalf("RedactTo(64MiB) error: %v", err)
	}
	after := heapInuseBytes()

	duringGrowth := int64(src.duringHeap) - int64(base)
	afterGrowth := int64(after) - int64(base)
	t.Logf("RedactTo 64 MiB single line HeapInuse: base=%.2f MiB, during=%.2f MiB (growth=%+.2f MiB), after=%.2f MiB (growth=%+.2f MiB), written=%d",
		float64(base)/(1<<20), float64(src.duringHeap)/(1<<20), float64(duringGrowth)/(1<<20),
		float64(after)/(1<<20), float64(afterGrowth)/(1<<20), dst.total)

	if bytes.Contains(dst.head, []byte("head_secret_token_999")) {
		t.Errorf("head secret leaked: %q", dst.head)
	}
	if !bytes.Contains(dst.head, []byte("Bearer [TOKEN_REDACTED]")) {
		t.Errorf("missing head Bearer placeholder: %q", dst.head)
	}
	if bytes.Contains(dst.tail, []byte("AKIAIOSFODNN7EXAMPLE")) {
		t.Errorf("tail AKIA secret leaked: %q", dst.tail)
	}
	if !bytes.Contains(dst.tail, []byte("[AWS_ACCESS_KEY_REDACTED]")) {
		t.Errorf("missing tail AKIA placeholder: %q", dst.tail)
	}
	if duringGrowth >= maxGrowth {
		t.Errorf("RedactTo 64 MiB during-line HeapInuse growth = %.2f MiB, want < 8 MiB", float64(duringGrowth)/(1<<20))
	}
	if afterGrowth >= maxGrowth {
		t.Errorf("RedactTo 64 MiB after-line HeapInuse growth = %.2f MiB, want < 8 MiB", float64(afterGrowth)/(1<<20))
	}
}

func TestSpillMemoryBoundedRedactionOn(t *testing.T) {
	const (
		chunkSize = 32 << 10
		maxGrowth = 8 << 20
	)
	// 16 MiB is still far past maxCarry and the spill threshold; the full
	// 64 MiB run is too slow under the race detector, which CI always uses.
	totalBytes := 64 << 20
	if raceEnabled {
		totalBytes = 16 << 20
	}
	chunk := bytes.Repeat([]byte{'a'}, chunkSize)

	l, err := New(t.TempDir(), []string{"bash"}, true)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer func() {
		if err := l.Close(0); err != nil {
			t.Errorf("Close() error: %v", err)
		}
	}()

	base := heapInuseBytes()

	for written := 0; written < totalBytes; written += chunkSize {
		if _, err := l.Write(chunk); err != nil {
			t.Fatalf("Write() error: %v", err)
		}
	}
	during := heapInuseBytes()

	if _, err := l.Write([]byte("\nshort row\n")); err != nil {
		t.Fatalf("Write() tail error: %v", err)
	}
	after := heapInuseBytes()

	duringGrowth := int64(during) - int64(base)
	afterGrowth := int64(after) - int64(base)
	carryCap := 0
	if l.term.streamRedactor != nil {
		carryCap = cap(l.term.streamRedactor.carry)
	}
	t.Logf("%d MiB newline-free (redaction ON) HeapInuse: base=%.2f MiB, during=%.2f MiB (growth=%+.2f MiB), after=%.2f MiB (growth=%+.2f MiB); caps: cells=%d scratch=%d spillBuf=%d carry=%d",
		totalBytes>>20,
		float64(base)/(1<<20),
		float64(during)/(1<<20),
		float64(duringGrowth)/(1<<20),
		float64(after)/(1<<20),
		float64(afterGrowth)/(1<<20),
		cap(l.term.line.cells),
		cap(l.term.lineScratch),
		cap(l.term.spillBuf),
		carryCap,
	)

	if carryCap > maxRecycledScratchCap {
		t.Errorf("streamRedactor.carry cap = %d after short row, want <= %d", carryCap, maxRecycledScratchCap)
	}
	runtime.KeepAlive(l)

	if duringGrowth >= maxGrowth {
		t.Errorf("during-row HeapInuse growth = %.2f MiB, want < 8 MiB", float64(duringGrowth)/(1<<20))
	}
	if afterGrowth >= maxGrowth {
		t.Errorf("after-row HeapInuse growth = %.2f MiB, want < 8 MiB", float64(afterGrowth)/(1<<20))
	}
}
