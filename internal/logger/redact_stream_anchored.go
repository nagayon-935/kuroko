package logger

import (
	"bytes"
	"unicode/utf8"
)

// streamKeywords lists every literal keyword that can start or gate a
// redaction rule (including multi-word NW prefixes and PEM markers).
// maxKeywordLen is computed from this table so the fast path never splits
// a keyword across chunks.
var (
	streamKeywords = []string{
		"AKIA",
		"aws_secret_access_key",
		"secret_key",
		"secret",
		"bearer",
		"identified",
		"password",
		"key-string",
		"authentication-key",
		"pre-shared-key",
		"encrypted-password",
		"message-digest-key",
		"key",
		"snmp-server",
		"community",
		"enable",
		"username",
		"tacacs-server",
		"radius-server",
		"neighbor",
		"-----BEGIN",
	}

	maxKeywordLen = computeMaxKeywordLen(streamKeywords)
)

func computeMaxKeywordLen(kws []string) int {
	m := 0
	for _, kw := range kws {
		if len(kw) > m {
			m = len(kw)
		}
	}
	return m
}

func (s *lineStreamRedactor) couldStillAnchor() bool {
	if !s.canAnchor {
		return false
	}
	if s.canAcceptPrompt {
		if s.promptTail {
			s.promptTailPure = couldBeNWPromptRest(s.carry, s.promptTailInMode)
			return s.promptTailPure || couldBeAnchoredBareOrPrompt(s.withPromptStub(s.carry))
		}
		return couldBeAnchoredBareOrPrompt(s.carry)
	}
	return couldBeBareCommand(s.carry)
}

// keepsPromptAnchor reports whether an overflow cut may keep the anchored
// state: the row is still at its start-of-prompt state and the whole carry is
// a possible network-prompt prefix (hostname and mode bytes only), counting
// the prompt head already emitted by an earlier cut.
func (s *lineStreamRedactor) keepsPromptAnchor() bool {
	if !s.canAnchor || !s.canAcceptPrompt {
		return false
	}
	if s.promptTail {
		return couldBeNWPromptRest(s.carry, s.promptTailInMode)
	}
	return couldBeNWPromptPrefix(s.carry)
}

// promptStub returns the bytes that stand in for the prompt head already
// emitted by an overflow cut: a hostname letter, plus an open mode paren when
// the cut fell inside the mode part, so the carry parses as a prompt again.
func (s *lineStreamRedactor) promptStub() string {
	if s.promptTailInMode {
		return "h(c"
	}
	return "h"
}

func (s *lineStreamRedactor) withPromptStub(b []byte) []byte {
	stub := s.promptStub()
	out := make([]byte, 0, len(stub)+len(b))
	return append(append(out, stub...), b...)
}

func (s *lineStreamRedactor) updateAnchorOnEmit(emitted []byte) {
	if !s.canAnchor || len(emitted) == 0 {
		return
	}
	if isAllASCIIWhitespace(emitted) {
		if s.canAcceptPrompt && (emitted[0] == ' ' || emitted[0] == '\t') {
			s.canAcceptPrompt = false
		}
		return
	}
	if s.canAcceptPrompt {
		if _, rest, ok := SplitAnyPrompt(emitted); ok && isAllASCIIWhitespace(rest) {
			s.canAcceptPrompt = false
			return
		}
	}
	s.canAnchor = false
	s.canAcceptPrompt = false
}

func isAllASCIIWhitespace(b []byte) bool {
	for _, c := range b {
		if !isASCIIWhitespace(c) {
			return false
		}
	}
	return true
}

// couldBeAnchoredBareOrPrompt reports whether appending more bytes to carry
// (starting at column 0) could still yield an anchored nwBareSecretPattern
// match, either directly or after a recognised shell/network prompt.
func couldBeAnchoredBareOrPrompt(carry []byte) bool {
	if couldBeBareCommand(carry) {
		return true
	}
	if _, cmd, ok := SplitAnyPrompt(carry); ok {
		return couldBeBareCommand(cmd)
	}
	return couldBeNWPromptPrefix(carry) || couldBeShellPromptPrefix(carry)
}

func foldASCIIKeywordByte(b []byte) (byte, int) {
	if b[0] < 0x80 {
		c := b[0]
		if 'A' <= c && c <= 'Z' {
			c |= 0x20
		}
		return c, 1
	}
	r, sz := utf8.DecodeRune(b)
	switch r {
	case '\u017f':
		return 's', sz
	case '\u212a':
		return 'k', sz
	default:
		return 0, sz
	}
}

func matchFoldedPrefixOrExact(tok []byte, kw string) (prefix, exact bool) {
	i, k := 0, 0
	for i < len(tok) && k < len(kw) {
		c, sz := foldASCIIKeywordByte(tok[i:])
		if c != kw[k] {
			return false, false
		}
		i += sz
		k++
	}
	if i < len(tok) {
		return false, false
	}
	return true, k == len(kw)
}

func isNWTypeToken(tok []byte) bool {
	if (len(tok) == 1 || len(tok) == 2) && tok[0] >= '0' && tok[0] <= '9' && (len(tok) == 1 || (tok[1] >= '0' && tok[1] <= '9')) {
		return true
	}
	for _, kw := range []string{"sha512", "sha256", "md5", "scrypt"} {
		if _, exact := matchFoldedPrefixOrExact(tok, kw); exact {
			return true
		}
	}
	return false
}

func isBareTrailing(rest []byte) bool {
	i := 0
	for i < len(rest) && isASCIIWhitespace(rest[i]) {
		i++
	}
	if i < len(rest) && rest[i] == ';' {
		i++
		for i < len(rest) && isASCIIWhitespace(rest[i]) {
			i++
		}
	}
	return i == len(rest)
}

func checkBareValue(rest []byte) bool {
	if len(rest) == 0 {
		return true
	}
	if rest[0] == '"' {
		closeIdx := bytes.IndexByte(rest[1:], '"')
		if closeIdx < 0 || (closeIdx >= 4 && isBareTrailing(rest[closeIdx+2:])) {
			return true
		}
		// Not a complete quoted value: it can still match the \S{4,}
		// alternative of nwBareSecretPattern, checked below.
	}
	end := 0
	for end < len(rest) && !isASCIIWhitespace(rest[end]) {
		end++
	}
	return end == len(rest) || (end >= 4 && isBareTrailing(rest[end:]))
}

func couldBeBareCommand(b []byte) bool {
	i := 0
	for i < len(b) && isASCIIWhitespace(b[i]) {
		i++
	}
	if i == len(b) {
		return true
	}
	start := i
	for i < len(b) && !isASCIIWhitespace(b[i]) {
		i++
	}
	tok := b[start:i]
	if i == len(b) {
		for _, kw := range []string{"password", "secret", "key"} {
			if p, _ := matchFoldedPrefixOrExact(tok, kw); p {
				return true
			}
		}
		return false
	}
	matchedKW := false
	for _, kw := range []string{"password", "secret", "key"} {
		if _, exact := matchFoldedPrefixOrExact(tok, kw); exact {
			matchedKW = true
			break
		}
	}
	if !matchedKW {
		return false
	}
	for i < len(b) && isASCIIWhitespace(b[i]) {
		i++
	}
	if i == len(b) {
		return true
	}
	if b[i] == '"' {
		return checkBareValue(b[i:])
	}
	v2Start := i
	for i < len(b) && !isASCIIWhitespace(b[i]) {
		i++
	}
	if i == len(b) {
		return true
	}
	tok2 := b[v2Start:i]
	if isNWTypeToken(tok2) {
		j := i
		for j < len(b) && isASCIIWhitespace(b[j]) {
			j++
		}
		if checkBareValue(b[j:]) {
			return true
		}
	}
	return len(tok2) >= 4 && isBareTrailing(b[i:])
}

func couldBeNWPromptPrefix(b []byte) bool {
	if len(b) == 0 || !isASCIILetter(b[0]) {
		return false
	}
	return couldBeNWPromptRest(b[1:], false)
}

// promptByteClass maps each byte to the prompt character classes it belongs
// to, so the long-prompt scan below is a table lookup per byte.
var promptByteClass = func() (t [256]uint8) {
	for i := range t {
		c := byte(i)
		if isHostByte(c) {
			t[i] |= promptHostBit
		}
		if isModeByte(c) {
			t[i] |= promptModeBit
		}
	}
	return t
}()

const (
	promptHostBit uint8 = 1 << iota
	promptModeBit
)

// couldBeNWPromptRest reports whether rest continues a network prompt whose
// hostname letter (and, when inMode, the "(" and first mode byte) has already
// been consumed.
func couldBeNWPromptRest(rest []byte, inMode bool) bool {
	i := 0
	if !inMode {
		for i < len(rest) && promptByteClass[rest[i]]&promptHostBit != 0 {
			i++
		}
		if i == len(rest) {
			return true
		}
		if rest[i] != '(' {
			return false
		}
		i++
		if i == len(rest) {
			return true
		}
		if !isASCIIAlnum(rest[i]) {
			return false
		}
		i++
	}
	for i < len(rest) && promptByteClass[rest[i]]&promptModeBit != 0 {
		i++
	}
	return i == len(rest) || (rest[i] == ')' && i+1 == len(rest))
}

func couldBeShellPromptPrefix(b []byte) bool {
	if len(b) == 0 || len(b) >= maxPromptLen {
		return false
	}
	if b[0] == ' ' || b[0] == '\t' {
		return false
	}
	body := b
	// Strip at most one trailing incomplete UTF-8 rune (e.g. partial ❯, ➔, or
	// Unicode space such as NBSP).
	for n := 1; n <= min(len(body), utf8.UTFMax-1); n++ {
		tail := body[len(body)-n:]
		if utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				body = body[:len(body)-n]
			}
			break
		}
	}
	// Strip at most one trailing 1-byte prompt indicator starter waiting for ' '.
	if len(body) > 0 {
		switch body[len(body)-1] {
		case '$', '#', '%', '>':
			body = body[:len(body)-1]
		}
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return true
	}
	if trimmed[0] == '#' || trimmed[0] == '>' || trimmed[0] == '.' {
		return false
	}
	for _, c := range trimmed {
		if isASCIIAlnum(c) {
			continue
		}
		switch c {
		case '_', '-', '.', '+', ' ', '@', ':', '~', '/', '[', ']', '(', ')':
			continue
		default:
			return false
		}
	}
	return true
}
