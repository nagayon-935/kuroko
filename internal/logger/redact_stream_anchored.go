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

// overflowCut chooses a cut index <= len(carry)-tailBytes that avoids splitting
// UTF-8 runes, AKIA keys, AWS secret assignments, or PEM BEGIN markers.
func (s *lineStreamRedactor) overflowCut(carry []byte) int {
	limit := len(carry) - s.tailLimit()
	if limit <= 0 {
		limit = len(carry) / 2
	}
	for i := limit - 1; i >= 0; i-- {
		if isASCIIWhitespace(carry[i]) {
			cut := i + 1
			if !endsWithPendingKeyword(carry[:cut]) {
				return cut
			}
		}
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(carry[cut]) {
		cut--
	}
	if akiaStart := max(0, cut-19); cut > akiaStart {
		if idx := bytes.LastIndex(carry[akiaStart:cut], []byte("AKIA")); idx >= 0 && akiaStart+idx > 0 {
			cut = akiaStart + idx
		}
	}
	if awsStart := max(0, cut-64); cut > awsStart {
		if loc := awsSecretHeadRe.FindIndex(carry[awsStart:cut]); loc != nil && awsStart+loc[0] > 0 {
			cut = awsStart + loc[0]
		}
	}
	if pemStart := max(0, cut-pemBeginLookahead); cut > pemStart {
		if idx := bytes.LastIndex(carry[pemStart:cut], pemBeginMarker); idx >= 0 && pemStart+idx > 0 {
			cut = pemStart + idx
		}
	}
	if cut <= 0 {
		cut = limit
		for cut > 1 && !utf8.RuneStart(carry[cut]) {
			cut--
		}
	}
	return cut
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
		return closeIdx < 0 || (closeIdx >= 4 && isBareTrailing(rest[closeIdx+2:]))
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
	i := 1
	for i < len(b) && isHostByte(b[i]) {
		i++
	}
	if i == len(b) {
		return true
	}
	if b[i] != '(' {
		return false
	}
	i++
	if i == len(b) {
		return true
	}
	if !isASCIIAlnum(b[i]) {
		return false
	}
	i++
	for i < len(b) && isModeByte(b[i]) {
		i++
	}
	return i == len(b) || (b[i] == ')' && i+1 == len(b))
}

func couldBeShellPromptPrefix(b []byte) bool {
	if len(b) == 0 || len(b) > maxPromptLen {
		return false
	}
	if b[0] == ' ' || b[0] == '\t' || b[0] == '#' || b[0] == '>' || b[0] == '.' {
		return false
	}
	for i, c := range b {
		if isASCIIAlnum(c) {
			continue
		}
		switch c {
		case '_', '-', '.', '+', ' ', '@', ':', '~', '/', '[', ']', '(', ')':
			continue
		case '$', '#', '%', '>':
			return i == len(b)-1
		default:
			return false
		}
	}
	return true
}
