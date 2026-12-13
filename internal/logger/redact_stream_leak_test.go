package logger

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestStreamRedactOverflowAKIAStraddlingCut(t *testing.T) {
	const akia = "AKIAZ9Q8W7E6R5T4Y3U2"
	for _, delta := range []int{1, 2, 3} {
		if raceEnabled && delta != 2 {
			continue
		}
		padLen := defaultMaxCarry - defaultRedactTailBytes - delta
		row := []byte(strings.Repeat("x", padLen) + akia + strings.Repeat("y", 5000))
		line := append(append([]byte(nil), row...), '\n')

		var dst bytes.Buffer
		if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte(akia)) {
			t.Errorf("RedactTo leaked full AWS access key %q at padLen=%d", akia, padLen)
		}

		if raceEnabled {
			continue
		}
		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 0, streamChunkSize, 0, 0)
		if bytes.Contains(gotTerm, []byte(akia)) {
			t.Errorf("terminal spill leaked full AWS access key %q at padLen=%d", akia, padLen)
		}
	}
}

func TestStreamRedactOverflowSecretClosingInTailWindow(t *testing.T) {
	t.Run("SQL password closing in tailBytes", func(t *testing.T) {
		prefix := "x=1;IDENTIFIED BY '"
		secret := strings.Repeat("S", defaultMaxCarry-defaultRedactTailBytes-len(prefix)+10) + "_SQL_TAIL_LEAK"
		row := []byte(prefix + secret + "'; SELECT " + strings.Repeat("1", 5000))
		line := append(append([]byte(nil), row...), '\n')

		var dst bytes.Buffer
		if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte("_SQL_TAIL_LEAK")) {
			t.Errorf("RedactTo leaked SQL password closing inside tail window")
		}

		if raceEnabled {
			return
		}
		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 0, streamChunkSize, 0, 0)
		if bytes.Contains(gotTerm, []byte("_SQL_TAIL_LEAK")) {
			t.Errorf("terminal spill leaked SQL password closing inside tail window")
		}
	})

	t.Run("NW quoted secret closing in tailBytes", func(t *testing.T) {
		if raceEnabled {
			t.Skip("production-size overflow case; covered by the Small variant under -race")
		}
		prefix := `x=1;encrypted-password "`
		secret := strings.Repeat("Q", defaultMaxCarry-defaultRedactTailBytes-len(prefix)+10) + "_NWQ_TAIL_LEAK"
		row := []byte(prefix + secret + `"; tail ` + strings.Repeat("1", 5000))
		line := append(append([]byte(nil), row...), '\n')

		var dst bytes.Buffer
		if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte("_NWQ_TAIL_LEAK")) {
			t.Errorf("RedactTo leaked NW quoted password closing inside tail window")
		}

		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 0, streamChunkSize, 0, 0)
		if bytes.Contains(gotTerm, []byte("_NWQ_TAIL_LEAK")) {
			t.Errorf("terminal spill leaked NW quoted password closing inside tail window")
		}
	})

	t.Run("Bearer token closing in tailBytes", func(t *testing.T) {
		if raceEnabled {
			t.Skip("production-size overflow case; covered by the Small variant under -race")
		}
		prefix := "Header:Bearer "
		secret := strings.Repeat("T", defaultMaxCarry-defaultRedactTailBytes-len(prefix)) + "_BEARER_TAIL_LEAK"
		row := []byte(prefix + secret + " " + strings.Repeat("z", 5000))
		line := append(append([]byte(nil), row...), '\n')

		var dst bytes.Buffer
		if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte("_BEARER_TAIL_LEAK")) {
			t.Errorf("RedactTo leaked Bearer token tail closing inside tail window")
		}

		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 0, streamChunkSize, 0, 0)
		if bytes.Contains(gotTerm, []byte("_BEARER_TAIL_LEAK")) {
			t.Errorf("terminal spill leaked Bearer token tail closing inside tail window")
		}
	})

	t.Run("Minified JSON Bearer keyword straddling limit", func(t *testing.T) {
		// testStreamMaxCarry=256, testStreamTailBytes=32 -> limit=224.
		// "key" disables the keyword-free fast path; within 256 bytes, "Bear" ends at 224
		// and `er jwt_secret_1","c":"hi m` (with space inside quotes) sits in 224..256.
		head := `{"key":"`
		mid := `","b":"Bear`
		fill := strings.Repeat("x", 224-len(head)-len(mid))
		row := []byte(head + fill + mid + `er jwt_secret_1","c":"hi mom_padding"}`)

		want := RedactText(row)
		if bytes.Contains(want, []byte("jwt_secret_1")) {
			t.Fatalf("RedactText unexpectedly kept secret: %s", want)
		}
		gotDirect := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotDirect, []byte("jwt_secret_1")) {
			t.Errorf("direct stream leaked Bearer token in minified JSON:\n got: %s\nwant: %s", gotDirect, want)
		}
		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotTerm, []byte("jwt_secret_1")) {
			t.Errorf("terminal spill leaked Bearer token in minified JSON:\n got: %s\nwant: %s", gotTerm, want)
		}
	})
}

func TestStreamRedactPendingKeywordOver256Bytes(t *testing.T) {
	cases := []struct {
		name      string
		preLimit  string
		postLimit string
		secret    string
	}{
		{
			name:      "username with long principal + secret",
			preLimit:  "username " + strings.Repeat("u", 260) + " ",
			postLimit: "secret 5 $1$mERr$hx5rVt7rPNoS4wqbXKX7m0",
			secret:    "$1$mERr$hx5rVt7rPNoS4wqbXKX7m0",
		},
		{
			name:      "enable with >256 spaces before secret",
			preLimit:  "enable" + strings.Repeat(" ", 260),
			postLimit: "secret 5 $1$mERr$hx5rVt7rPNoS4wqbXKX7m0",
			secret:    "$1$mERr$hx5rVt7rPNoS4wqbXKX7m0",
		},
		{
			name:      "neighbor with long identifier + password",
			preLimit:  "neighbor " + strings.Repeat("n", 260) + " ",
			postLimit: "password 7 0822455D0A16",
			secret:    "0822455D0A16",
		},
		{
			name:      "identified + >256 spaces + by 'secret'",
			preLimit:  "ALTER USER app IDENTIFIED" + strings.Repeat(" ", 260),
			postLimit: "BY 'super_secret_sql_pw';",
			secret:    "super_secret_sql_pw",
		},
		{
			name:      "aws_secret_access_key + >256 spaces + = key",
			preLimit:  "aws_secret_access_key" + strings.Repeat(" ", 260),
			postLimit: "= " + awsKey40,
			secret:    awsKey40,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pad := 4096 - len(tc.preLimit)
			row := []byte(strings.Repeat("p", pad-1) + " " + tc.preLimit + tc.postLimit + " " + strings.Repeat("t", 5000))
			line := append(append([]byte(nil), row...), '\n')
			whole := RedactText(line)
			if bytes.Contains(whole, []byte(tc.secret)) {
				t.Fatalf("RedactText failed to mask %q", tc.secret)
			}

			var dst bytes.Buffer
			if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(dst.Bytes(), []byte(tc.secret)) {
				t.Errorf("RedactTo leaked secret %q on >256-byte pending keyword construct", tc.secret)
			}
			if !bytes.Equal(dst.Bytes(), whole) {
				t.Errorf("RedactTo output differed from RedactText")
			}

			gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 4096, 4096, 0, 0)
			if bytes.Contains(gotTerm, []byte(tc.secret)) {
				t.Errorf("terminal spill leaked secret %q on >256-byte pending keyword construct", tc.secret)
			}
			if !bytes.Equal(stripCommandMetaLines(gotTerm), whole) {
				t.Errorf("terminal spill output differed from RedactText")
			}
		})
	}
}

func TestStreamRedactAnchoredPromptVTabAndBareOverflow(t *testing.T) {
	t.Run("arrow and unicode-space shell prompts split across chunk", func(t *testing.T) {
		prompts := []struct {
			name string
			row  string
		}{
			{"starship heavy arrow", "(my-venv) user@host/" + strings.Repeat("d", 42) + " ❯ password 7 0822455D0A16"},
			{"light arrow split mid-rune", "(my-venv) user@host/" + strings.Repeat("d", 42) + " ➔ password 7 0822455D0A16"},
			{"tab before prompt indicator", "(my-venv) user@host/" + strings.Repeat("d", 42) + "\t$ password 7 0822455D0A16"},
			{"nbsp before prompt indicator", "(my-venv) user@host/" + strings.Repeat("d", 42) + "\u00a0$ password 7 0822455D0A16"},
			{"raw hash prompt", "# password 7 0822455D0A16"},
			{"raw gt prompt", "> password 7 0822455D0A16"},
		}
		for _, tc := range prompts {
			t.Run(tc.name, func(t *testing.T) {
				row := []byte(tc.row)
				want := RedactText(row)
				if bytes.Contains(want, []byte("0822455D0A16")) {
					t.Fatalf("RedactText unexpectedly kept bare secret: %q", want)
				}
				chunkSz := testStreamChunkSize
				if strings.HasPrefix(tc.row, "# ") || strings.HasPrefix(tc.row, "> ") {
					// Split right after '#' or '>' so couldBeShellPromptPrefix is exercised.
					chunkSz = 1
				}
				gotDirect := runStreamRedactorDirect(t, [][]byte{row}, chunkSz, testStreamTailBytes, testStreamMaxCarry)
				if !bytes.Equal(gotDirect, want) {
					t.Errorf("direct stream mismatch:\n got: %q\nwant: %q", gotDirect, want)
				}
				// Terminal strips raw control bytes (< 0x20, e.g. '\t'), so skip terminal equality check for raw tab.
				if !strings.Contains(tc.row, "\t") {
					maxCols := testStreamMaxCols
					if chunkSz == 1 {
						maxCols = 1
					}
					gotTermRaw := runTerminalSpillRedacted(t, [][]byte{row}, false, maxCols, chunkSz, testStreamTailBytes, testStreamMaxCarry)
					gotTerm := bytes.TrimSuffix(stripCommandMetaLines(gotTermRaw), []byte("\n"))
					if !bytes.Equal(gotTerm, want) {
						t.Errorf("terminal spill mismatch:\n got: %q\nwant: %q", gotTerm, want)
					}
				}
			})
		}
		// Verify couldBeShellPromptPrefix accepts raw '#' and '>' single-byte prefixes.
		for _, prefix := range []string{"#", ">", "(venv) user@host/a \xe2", "(venv) user@host/a \xe2\x9d", "(venv) user@host/a\t", "(venv) user@host/a\u00a0"} {
			if !couldBeShellPromptPrefix([]byte(prefix)) {
				t.Errorf("couldBeShellPromptPrefix(%q) = false, want true", prefix)
			}
		}
	})

	t.Run("vertical tab 0x0b inside secret token", func(t *testing.T) {
		pre := "enable secret 5 headSecret\v"
		pad := 4096 - len(pre)
		row := []byte(strings.Repeat("a", pad-1) + " " + pre + "tailSecretLeak " + strings.Repeat("b", 5000))
		line := append(append([]byte(nil), row...), '\n')
		want := RedactText(line)
		if bytes.Contains(want, []byte("tailSecretLeak")) {
			t.Fatalf("RedactText unexpectedly kept tailSecretLeak")
		}
		var dst bytes.Buffer
		if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(dst.Bytes(), []byte("tailSecretLeak")) {
			t.Errorf("RedactTo split \\S+ secret on vertical tab \\v and leaked tailSecretLeak")
		}

		// Also verify overflow-discard mode does not terminate on '\v'.
		longVal := makeUniqueSecret(260, "") + "\vtailSecretLeak"
		overflowRow := []byte("enable secret 5 " + longVal + " trailing")
		gotDirect := runStreamRedactorDirect(t, [][]byte{overflowRow}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotDirect, []byte("tailSecretLeak")) {
			t.Errorf("overflow-discard terminated on \\v and leaked tailSecretLeak: %q", gotDirect)
		}

		// Logger spill path discards control bytes < 0x20, so the merged token must also stay redacted.
		gotTerm := runTerminalSpillRedacted(t, [][]byte{row}, false, 64, 4096, 0, 0)
		if bytes.Contains(gotTerm, []byte("tailSecretLeak")) {
			t.Errorf("terminal spill leaked tailSecretLeak")
		}
	})

	t.Run("bare secret after >maxCarry leading spaces", func(t *testing.T) {
		row := []byte(strings.Repeat(" ", 260) + "password 7 0822455D0A16")
		want := RedactText(row)
		if bytes.Contains(want, []byte("0822455D0A16")) {
			t.Fatalf("RedactText unexpectedly kept bare secret")
		}
		gotDirect := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotDirect, []byte("0822455D0A16")) {
			t.Errorf("direct stream leaked bare secret after leading spaces: %q", gotDirect)
		}
		gotTermRaw := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotTermRaw, []byte("0822455D0A16")) {
			t.Errorf("terminal spill leaked bare secret after leading spaces: %q", gotTermRaw)
		}
	})

	t.Run("bare secret after >maxCarry prompt plus spaces", func(t *testing.T) {
		row := []byte("user@host:~$ " + strings.Repeat(" ", 260) + "password 7 0822455D0A16")
		want := RedactText(row)
		if bytes.Contains(want, []byte("0822455D0A16")) {
			t.Fatalf("RedactText unexpectedly kept bare secret")
		}
		gotDirect := runStreamRedactorDirect(t, [][]byte{row}, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotDirect, []byte("0822455D0A16")) {
			t.Errorf("direct stream leaked bare secret after prompt+spaces: %q", gotDirect)
		}
		gotTermRaw := runTerminalSpillRedacted(t, [][]byte{row}, false, testStreamMaxCols, testStreamChunkSize, testStreamTailBytes, testStreamMaxCarry)
		if bytes.Contains(gotTermRaw, []byte("0822455D0A16")) {
			t.Errorf("terminal spill leaked bare secret after prompt+spaces: %q", gotTermRaw)
		}
	})
}

func TestStreamRedactAdversarialLinearity(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing ratio is meaningless in -short mode or under the race detector")
	}

	buildRow := func(size int) []byte {
		const unit = `key 'x' password "y" username u     `
		reps := (size + len(unit) - 1) / len(unit)
		var b bytes.Buffer
		b.Grow(reps*len(unit) + 64)
		for i := 0; i < reps; i++ {
			b.WriteString(unit)
		}
		b.WriteString("enable secret 5 super_secret_tail_val")
		return b.Bytes()
	}

	row1 := buildRow(1 << 20)
	row8 := buildRow(8 << 20)

	t.Run("RedactTo", func(t *testing.T) {
		run := func(row []byte) (time.Duration, []byte) {
			line := append(append([]byte(nil), row...), '\n')
			var dst tailCaptureWriter
			start := time.Now()
			if err := RedactTo(&dst, bytes.NewReader(line)); err != nil {
				t.Fatal(err)
			}
			return time.Since(start), dst.tail
		}
		d1, tail1 := run(row1)
		d8, tail8 := run(row8)
		if bytes.Contains(tail1, []byte("super_secret_tail_val")) || bytes.Contains(tail8, []byte("super_secret_tail_val")) {
			t.Fatalf("RedactTo leaked trailing secret")
		}
		base := max(d1, 5*time.Millisecond)
		ratio := float64(d8) / float64(base)
		t.Logf("RedactTo adversarial: 1 MiB=%v, 8 MiB=%v, ratio=%.2fx", d1, d8, ratio)
		if ratio >= 16 {
			t.Errorf("RedactTo appears super-linear: 1 MiB=%v, 8 MiB=%v, ratio=%.2fx (want < 16x)", d1, d8, ratio)
		}
	})

	t.Run("Logger spill", func(t *testing.T) {
		run := func(row []byte) (time.Duration, []byte) {
			var dst tailCaptureWriter
			term := newTerminal(&dst, true, false)
			start := time.Now()
			for off := 0; off < len(row); off += streamChunkSize {
				end := min(off+streamChunkSize, len(row))
				if err := term.feed(row[off:end]); err != nil {
					t.Fatal(err)
				}
			}
			if err := term.feed([]byte("\n")); err != nil {
				t.Fatal(err)
			}
			if err := term.finish(); err != nil {
				t.Fatal(err)
			}
			return time.Since(start), dst.tail
		}
		d1, tail1 := run(row1)
		d8, tail8 := run(row8)
		if bytes.Contains(tail1, []byte("super_secret_tail_val")) || bytes.Contains(tail8, []byte("super_secret_tail_val")) {
			t.Fatalf("Logger spill leaked trailing secret")
		}
		base := max(d1, 5*time.Millisecond)
		ratio := float64(d8) / float64(base)
		t.Logf("Logger spill adversarial: 1 MiB=%v, 8 MiB=%v, ratio=%.2fx", d1, d8, ratio)
		if ratio >= 16 {
			t.Errorf("Logger spill appears super-linear: 1 MiB=%v, 8 MiB=%v, ratio=%.2fx (want < 16x)", d1, d8, ratio)
		}
	})

	// Also verify long contiguous whitespace runs after a pending keyword stay fast.
	t.Run("long whitespace run after pending keyword", func(t *testing.T) {
		row := []byte("enable" + strings.Repeat(" ", 512<<10) + "secret 5 long_ws_secret_val\n")
		var dst tailCaptureWriter
		start := time.Now()
		if err := RedactTo(&dst, bytes.NewReader(row)); err != nil {
			t.Fatal(err)
		}
		d := time.Since(start)
		t.Logf("512 KiB whitespace after enable: %v", d)
		if bytes.Contains(dst.tail, []byte("long_ws_secret_val")) {
			t.Fatalf("leaked secret after 512 KiB whitespace")
		}
		if !bytes.Contains(dst.tail, []byte("[SECRET_REDACTED]")) {
			t.Fatalf("missing placeholder after 512 KiB whitespace: %q", dst.tail)
		}
	})
}
