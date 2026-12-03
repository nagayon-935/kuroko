package viewer

import (
	"fmt"
	"strings"
	"unicode"
)

func isASCII[T string | []byte](s T) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// lineMatches reports strings.Contains(strings.ToLower(line), lowerQuery)
// without allocating when both line and the original query are pure ASCII
// (ASCII case folding then equals ToLower). Otherwise it falls back to the
// exact ToLower comparison, since ToLower can map non-ASCII runes (e.g. U+212A,
// U+0130) to ASCII ones.
func lineMatches(line []byte, lowerQuery string, asciiQuery bool) bool {
	if asciiQuery && isASCII(line) {
		return containsFoldASCII(line, lowerQuery)
	}
	return strings.Contains(strings.ToLower(string(line)), lowerQuery)
}

// containsFoldASCII reports whether ASCII-lowercased line contains lowerQuery,
// which must already be ASCII-lowercase.
func containsFoldASCII(line []byte, lowerQuery string) bool {
	n := len(lowerQuery)
	if n == 0 {
		return true
	}
	first := lowerQuery[0]
	for i := 0; i+n <= len(line); i++ {
		c := line[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		j := 1
		for ; j < n; j++ {
			d := line[i+j]
			if 'A' <= d && d <= 'Z' {
				d += 'a' - 'A'
			}
			if d != lowerQuery[j] {
				break
			}
		}
		if j == n {
			return true
		}
	}
	return false
}

// highlightQuery wraps case-insensitive matches of query in line with ANSI
// highlight codes. Matching is done rune-by-rune with unicode.ToLower rather
// than via strings.ToLower(line) + strings.Index: ToLower can change a
// string's byte length (e.g. U+212A KELVIN SIGN → "k"), which would make an
// index found in the lowercased copy invalid to slice directly out of the
// original (differently-sized) string — a byte-offset table keyed by rune
// position keeps every slice bound valid by construction.
func highlightQuery(line string, query string, isActive bool) string {
	if query == "" {
		return line
	}
	queryRunes := []rune(query)
	lineRunes := []rune(line)

	byteOffsets := make([]int, len(lineRunes)+1)
	runeIndex := 0
	// Use offsets into the original bytes: invalid UTF-8 consumes one byte
	// even though its decoded replacement rune would encode as three.
	for byteIndex := range line {
		byteOffsets[runeIndex] = byteIndex
		runeIndex++
	}
	byteOffsets[len(lineRunes)] = len(line)

	var result strings.Builder
	lastByte := 0
	for i := 0; i <= len(lineRunes)-len(queryRunes); i++ {
		if !runesEqualFold(lineRunes[i:i+len(queryRunes)], queryRunes) {
			continue
		}
		startByte, endByte := byteOffsets[i], byteOffsets[i+len(queryRunes)]
		result.WriteString(line[lastByte:startByte])
		matchText := line[startByte:endByte]
		if isActive {
			fmt.Fprintf(&result, "\x1b[30;42m%s\x1b[0m", matchText)
		} else {
			fmt.Fprintf(&result, "\x1b[30;43m%s\x1b[0m", matchText)
		}
		lastByte = endByte
		i += len(queryRunes) - 1
	}
	result.WriteString(line[lastByte:])
	return result.String()
}

func runesEqualFold(a, b []rune) bool {
	for i := range a {
		if unicode.ToLower(a[i]) != unicode.ToLower(b[i]) {
			return false
		}
	}
	return true
}
