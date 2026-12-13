package logger

import (
	"bytes"
	"strings"
	"testing"
)

// The tests in this file mirror the production-size overflow regressions in
// redact_stream_leak_test.go with the small test configuration, so they stay
// cheap enough to run under the race detector.

func TestStreamRedactOverflowAKIAStraddlingCutSmall(t *testing.T) {
	const akia = "AKIAZ9Q8W7E6R5T4Y3U2"
	for _, delta := range []int{1, 2, 3} {
		padLen := testStreamMaxCarry - testStreamTailBytes - delta
		row := []byte(strings.Repeat("x", padLen) + akia + strings.Repeat("y", 4*testStreamMaxCarry))
		assertStreamNoLeakSmall(t, row, akia)
	}
}

func TestStreamRedactOverflowSecretClosingInTailWindowSmall(t *testing.T) {
	limit := testStreamMaxCarry - testStreamTailBytes
	tests := []struct {
		name   string
		prefix string
		marker string
		suffix string
		extra  int
	}{
		{"SQL password", "x=1;IDENTIFIED BY '", "_SQL_TAIL_LEAK", "'; SELECT ", 10},
		{"NW quoted secret", `x=1;encrypted-password "`, "_NWQ_TAIL_LEAK", `"; tail `, 10},
		{"Bearer token", "Header:Bearer ", "_BEARER_TAIL_LEAK", " ", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			secret := strings.Repeat("S", limit-len(tt.prefix)+tt.extra) + tt.marker
			row := []byte(tt.prefix + secret + tt.suffix + strings.Repeat("1", 4*testStreamMaxCarry))
			assertStreamNoLeakSmall(t, row, tt.marker)
		})
	}
}

func assertStreamNoLeakSmall(t *testing.T, row []byte, secret string) {
	t.Helper()
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(got, []byte(secret)) {
		t.Errorf("stream redactor leaked %q", secret)
	}
	gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(gotTerm, []byte(secret)) {
		t.Errorf("terminal spill leaked %q", secret)
	}
}

// A bare value that starts with a quote but continues past the closing quote
// still matches the \S{4,} alternative of nwBareSecretPattern, so the stream
// must keep holding the row instead of cutting after the keyword.
func TestStreamRedactBareQuotePrefixedUnquotedValue(t *testing.T) {
	rows := []string{
		`KeY ";;;;;;;;;;;;;;;;";;;;;;;;;;;;;;;;q`,
		`password "abcd"efgh-and-a-long-tail-value-0123456789`,
		`secret 5 "ab"cdefghijklmnopqrstuvwxyz0123456789`,
	}
	for _, r := range rows {
		row := []byte(r)
		want := RedactText(row)
		if bytes.Equal(want, row) {
			t.Fatalf("precondition: RedactText left %q unchanged", row)
		}
		got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if !bytes.Equal(got, want) {
			t.Errorf("stream mismatch on %q:\n got  %q\n want %q", row, got, want)
		}
		gotTerm := bytes.TrimSuffix(stripCommandMetaLines(runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)), []byte("\n"))
		if !bytes.Equal(gotTerm, want) {
			t.Errorf("terminal mismatch on %q:\n got  %q\n want %q", row, gotTerm, want)
		}
	}
}

// A username privilege/role chain longer than pendingTokenWindow pushes the
// leading "username" out of the examined tail; the stream must still hold
// the chain open (over-masking is fine, under-masking is not).
func TestStreamRedactLongUsernameRoleChain(t *testing.T) {
	const secret = "$9$chainSecretValue0123456789"
	chain := "username admin" + strings.Repeat(" role r privilege 15", 10) + " "
	for _, pad := range []int{0, 7, 33, 64} {
		cfg := strings.Repeat("p", 4096-len(chain)-1-pad) + " " + chain + strings.Repeat(" ", pad)
		line := cfg + "secret 9 " + secret + " " + strings.Repeat("t", 5000) + "\n"
		if bytes.Contains(RedactText([]byte(line)), []byte(secret)) {
			t.Fatalf("precondition: RedactText kept the secret")
		}
		var dst bytes.Buffer
		if err := RedactTo(&dst, strings.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte(secret)) {
			t.Errorf("RedactTo leaked secret after a long role chain (pad=%d)", pad)
		}
		row := []byte(strings.TrimSuffix(line, "\n"))
		assertStreamNoLeakSmall(t, row, secret)
	}
}

func TestStreamRedactOverflowCutBeforePendingKeyword(t *testing.T) {
	// The only whitespace candidate is pending on Bearer. The AKIA
	// lookback moves the cut before Bearer, leaving its value in carry.
	const keyword = "AKIABearer"
	const secret = "short-token"
	limit := testStreamMaxCarry - testStreamTailBytes
	row := []byte(strings.Repeat("x", limit-len(keyword)-4) + keyword + "    " + secret + " trailing log text" + strings.Repeat("z", 64))
	want := RedactText(row)
	if bytes.Contains(want, []byte(secret)) {
		t.Fatalf("RedactText leaked %q", secret)
	}
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if !bytes.Equal(got, want) {
		t.Errorf("direct stream mismatch:\n got %q\nwant %q", got, want)
	}
	gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if got := bytes.TrimSuffix(stripCommandMetaLines(gotTerm), []byte("\n")); !bytes.Equal(got, want) {
		t.Errorf("terminal spill mismatch:\n got %q\nwant %q", got, want)
	}
}

func TestStreamRedactOverflowCutAfterCompletedPendingValue(t *testing.T) {
	// With the match at offset zero, the cut advances past its value.
	const prefix = "Bearer "
	secret := makeUniqueSecret(testStreamMaxCarry-testStreamTailBytes-len(prefix)+8, "")
	row := []byte(prefix + secret + " trailing log text " + strings.Repeat("z", 64))
	want := RedactText(row)
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if !bytes.Equal(got, want) {
		t.Errorf("direct stream mismatch:\n got %q\nwant %q", got, want)
	}
	gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if got := bytes.TrimSuffix(stripCommandMetaLines(gotTerm), []byte("\n")); !bytes.Equal(got, want) {
		t.Errorf("terminal spill mismatch:\n got %q\nwant %q", got, want)
	}
}

func TestStreamRedactOverflowCutSplitsPendingKeyword(t *testing.T) {
	const secret = "short-token"
	row := []byte("x;enable" + strings.Repeat(" ", testStreamMaxCarry) + "secret 5 " + secret + " trailing log text")
	if bytes.Contains(RedactText(row), []byte(secret)) {
		t.Fatalf("RedactText leaked %q", secret)
	}
	assertStreamNoLeakSmall(t, row, secret)
}

func TestStreamRedactBareSecretAfterOverflowingNWPrompt(t *testing.T) {
	const secret = "0822455D0A16"
	long := strings.Repeat("u", testStreamMaxCarry+testStreamMaxCarry/4)
	for _, prompt := range []string{"Router(config-" + long + ")#", long + "#", "Router(" + long + ")>"} {
		row := []byte(prompt + "password 7 " + secret)
		want := RedactText(row)
		if bytes.Contains(want, []byte(secret)) {
			t.Fatalf("RedactText leaked %q", secret)
		}
		got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if !bytes.Equal(got, want) {
			t.Errorf("direct stream differed from RedactText:\n got  %q\n want %q", got, want)
		}
		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if got := bytes.TrimSuffix(stripCommandMetaLines(gotTerm), []byte("\n")); !bytes.Equal(got, want) {
			t.Errorf("terminal spill differed from RedactText:\n got  %q\n want %q", got, want)
		}
	}
}

// A prompt spanning several carries keeps its anchor across every cut, so the
// bare command after it is still masked exactly as RedactText does. A prompt
// that ends inside a full carry while a bare command could follow cannot be
// cut without dropping the anchor, so the rest of the row is over-masked by
// design; only "no leak" is asserted for that case.
func TestStreamRedactBareSecretAfterVeryLongNWPrompt(t *testing.T) {
	const secret = "0822455D0A16"
	long := strings.Repeat("u", 4*testStreamMaxCarry)
	for _, prompt := range []string{"Router(config-" + long + ")#", long + "#"} {
		row := []byte(prompt + "password 7 " + secret)
		want := RedactText(row)
		got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if !bytes.Equal(got, want) {
			t.Errorf("direct stream differed from RedactText:\n got  %q\n want %q", got, want)
		}
	}
}

func TestStreamRedactBareSecretLongValueAfterPromptOverMasks(t *testing.T) {
	const secret = "0822455D0A16"
	row := []byte(strings.Repeat("u", testStreamMaxCarry/2) + "#password 7 " + strings.Repeat("v", 2*testStreamMaxCarry) + secret)
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(got, []byte(secret)) || bytes.Contains(got, []byte("vvvvvvvvvvvvvvvv")) {
		t.Errorf("direct stream leaked the value: %q", got)
	}
	gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(gotTerm, []byte(secret)) {
		t.Errorf("terminal spill leaked %q", secret)
	}
}

// An overflowing Bearer value ends at the first non-token byte, not at
// whitespace: a second Bearer after ':' must still be masked.
func TestStreamRedactOverflowBearerValueEndsAtNonTokenByte(t *testing.T) {
	const second = "aaa0aaaaaaaaa"
	row := []byte("Bearer aaa0aaaaa" + strings.Repeat("y", 2*testStreamMaxCarry) + ":Bearer " + second)
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(got, []byte(second)) {
		t.Errorf("second Bearer value leaked: %q", got)
	}
	gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(gotTerm, []byte(second)) {
		t.Errorf("terminal spill leaked second Bearer value: %q", gotTerm)
	}
}

// A bare command whose quoted value is still open (an opening quote followed
// by blanks) can be completed after the carry fills, so it must stay open.
func TestStreamRedactOverflowBareUnclosedQuoteWithBlanks(t *testing.T) {
	row := []byte("KeY" + strings.Repeat(" ", 152) + `"` + strings.Repeat(" ", 253) + `" `)
	want := RedactText(row)
	if !bytes.Contains(want, []byte("[SECRET_REDACTED]")) {
		t.Fatalf("RedactText did not mask the quoted blanks: %q", want)
	}
	got := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
	if bytes.Contains(got, []byte(`"`+strings.Repeat(" ", 16))) {
		t.Errorf("direct stream left the quoted value unmasked: %q", got)
	}
}
