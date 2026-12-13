package logger

// pendingTokenWindow is the number of trailing whitespace-separated tokens
// examined by endsWithPendingKeywordTail and quote-open checks. The longest
// non-repeating pendingKeywordRe construct (e.g. "username X privilege Y role Z
// secret 5") is 8 tokens, well below 16, keeping each check O(token window)
// rather than O(len(buf)).
const pendingTokenWindow = 16

// pendingTokenTail returns the suffix of buf starting at the beginning of the
// last maxTokens whitespace-separated tokens (using RE2 \s: space, \t, \n, \f,
// \r). Because the slice starts at index 0 or immediately after whitespace, \b
// word-boundary semantics at index 0 match those in buf.
func pendingTokenTail(buf []byte, maxTokens int) []byte {
	i := len(buf)
	for i > 0 && isASCIIWhitespace(buf[i-1]) {
		i--
	}
	for tokens := 0; tokens < maxTokens && i > 0; tokens++ {
		for i > 0 && !isASCIIWhitespace(buf[i-1]) {
			i--
		}
		if tokens+1 == maxTokens {
			break
		}
		for i > 0 && isASCIIWhitespace(buf[i-1]) {
			i--
		}
	}
	return buf[i:]
}

// truncatedRoleChain reports whether tail was cut from buf inside what may be
// a "username X (privilege|role) Y ..." chain longer than pendingTokenWindow.
// The leading "username" is then outside tail, so the pending/open checks
// cannot see the construct; callers treat it as pending (over-hold rather
// than under-mask).
func truncatedRoleChain(buf, tail []byte) bool {
	if len(tail) == len(buf) {
		return false
	}
	i := 0
	for tok := 0; tok < 2 && i < len(tail); tok++ {
		start := i
		for i < len(tail) && !isASCIIWhitespace(tail[i]) {
			i++
		}
		if w := tail[start:i]; asciiEqualFold(w, "privilege") || asciiEqualFold(w, "role") {
			return true
		}
		for i < len(tail) && isASCIIWhitespace(tail[i]) {
			i++
		}
	}
	return false
}

func asciiEqualFold(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := range b {
		c := b[i]
		if 'A' <= c && c <= 'Z' {
			c |= 0x20
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func isOpenSQLQuoteAt(buf []byte, quoteIdx int) bool {
	if quoteIdx <= 0 || !isASCIIWhitespace(buf[quoteIdx-1]) {
		return false
	}
	tail := pendingTokenTail(buf[:quoteIdx+1], pendingTokenWindow)
	return scanStreamKeywords(tail) && openSQLQuoteRe.Match(tail)
}

func isOpenNWQuoteAt(buf []byte, quoteIdx int) bool {
	if quoteIdx <= 0 || !isASCIIWhitespace(buf[quoteIdx-1]) {
		return false
	}
	tail := pendingTokenTail(buf[:quoteIdx+1], pendingTokenWindow)
	if truncatedRoleChain(buf[:quoteIdx+1], tail) {
		return true
	}
	return scanStreamKeywords(tail) && openNWQuoteRe.Match(tail)
}

func endsWithPendingKeywordTail(buf []byte) bool {
	tail := pendingTokenTail(buf, pendingTokenWindow)
	return truncatedRoleChain(buf, tail) || (scanStreamKeywords(tail) && pendingKeywordRe.Match(tail))
}

// pendingKeywordStart returns -1 for a pending role chain whose start is
// outside the examined tail.
func pendingKeywordStart(buf []byte) (int, bool) {
	tail := pendingTokenTail(buf, pendingTokenWindow)
	if truncatedRoleChain(buf, tail) {
		return -1, true
	}
	if scanStreamKeywords(tail) {
		if loc := pendingKeywordRe.FindIndex(tail); loc != nil {
			return len(buf) - len(tail) + loc[0], true
		}
	}
	return 0, false
}
