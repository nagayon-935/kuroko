package logger

import (
	"bytes"
	"io"
	"unicode/utf8"
)

func (s *lineStreamRedactor) consumeDiscardedValue(chunk []byte) ([]byte, bool) {
	i := 0
	if s.discardSkipLeadingWS {
		for i < len(chunk) && isASCIIWhitespace(chunk[i]) {
			i++
		}
		if i == len(chunk) {
			return nil, false
		}
		s.discardSkipLeadingWS = false
	}
	for ; i < len(chunk); i++ {
		b := chunk[i]
		if s.discardBearer {
			// Mirror bearerTokenPattern's value: token bytes, then '='*.
			if b == '=' {
				s.discardBearerEq = true
				continue
			}
			if s.discardBearerEq || !isBearerTokenByte(b) {
				return chunk[i:], true
			}
			continue
		}
		if s.discardStopQuote != 0 && b == s.discardStopQuote {
			if s.discardConsumeQuote {
				return chunk[i+1:], true
			}
			return chunk[i:], true
		}
		if s.discardStopAnyQuote && (b == '\'' || b == '"') {
			return chunk[i:], true
		}
		if s.discardStopWS && isASCIIWhitespace(b) {
			return chunk[i:], true
		}
	}
	return nil, false
}

// isBearerTokenByte reports whether b can be part of a Bearer token value
// (the character class of bearerTokenPattern, before the trailing '=').
func isBearerTokenByte(b byte) bool {
	return isASCIIAlnum(b) || b == '_' || b == '-' || b == '.' || b == '~' || b == '+' || b == '/' || b == '\\'
}

func (s *lineStreamRedactor) handleOverflow(out io.Writer) error {
	if s.promptTail && !s.keepsPromptAnchor() && s.couldStillAnchor() {
		// The prompt ended inside the carry and what follows could still be a
		// bare command. Cutting would drop the anchor, and the carry may hold
		// the start of a bare value, so do not emit it: mask the rest of the
		// row.
		if _, err := out.Write([]byte("[SECRET_REDACTED]")); err != nil {
			return err
		}
		s.emittedAny = true
		s.canAnchor = false
		s.canAcceptPrompt = false
		s.prevWordChar = false
		s.clearCarry()
		s.mode = streamDiscardingRow
		return nil
	}
	if s.promptTail && s.promptTailPure && !scanStreamKeywords(s.carry) {
		// Still inside an overlong prompt and nothing in the carry can start
		// a secret: cut like the keyword-free fast path, keeping the anchor.
		cut := len(s.carry) - (maxKeywordLen + 1)
		if _, err := out.Write(s.carry[:cut]); err != nil {
			return err
		}
		s.promptTailInMode = s.promptTailInMode || bytes.IndexByte(s.carry[:cut], '(') >= 0
		s.emittedAny = true
		s.prevWordChar = isWordByte(s.carry[cut-1])
		s.shiftCarry(cut)
		return nil
	}
	if os, ok := findOpenSecret(s.carry, s.canAnchor, s.canAcceptPrompt); ok {
		if os.keywordStart > 0 {
			// Shift the prefix before the open secret out first so short
			// trailing secret prefixes (shorter than maxCarry) are not
			// prematurely over-masked before knowing whether they close.
			cut, _ := avoidStraddlingMatches(s.carry, os.keywordStart)
			if cut > 0 && cut < len(s.carry) {
				if _, err := out.Write(s.redactMidRow(s.carry[:cut])); err != nil {
					return err
				}
				s.updateAnchorOnEmit(s.carry[:cut])
				s.emittedAny = true
				s.prevWordChar = isWordByte(s.carry[cut-1])
				s.shiftCarry(cut)
				return nil
			}
		}
		if os.keywordStart > 0 {
			if _, err := out.Write(s.redactMidRow(s.carry[:os.keywordStart])); err != nil {
				return err
			}
		}
		if os.valueStart > os.keywordStart {
			if _, err := out.Write(s.carry[os.keywordStart:os.valueStart]); err != nil {
				return err
			}
		}
		if _, err := out.Write(os.placeholder); err != nil {
			return err
		}
		s.emittedAny = true
		s.canAnchor = false
		s.canAcceptPrompt = false
		s.prevWordChar = false
		s.clearCarry()
		if os.discardRow {
			s.mode = streamDiscardingRow
		} else {
			s.mode = streamDiscardingValue
			s.discardStopQuote = os.stopQuote
			s.discardConsumeQuote = os.consumeStopQuote
			s.discardStopWS = os.stopOnWS
			s.discardStopAnyQuote = os.stopAnyQuote
			s.discardSkipLeadingWS = os.skipLeadingWS
			s.discardBearer = os.bearer
		}
		return nil
	}

	cut, splitsPending := s.overflowCut(s.carry)
	if _, err := out.Write(s.redactMidRow(s.carry[:cut])); err != nil {
		return err
	}
	if !splitsPending && s.keepsPromptAnchor() {
		// The carry is all prompt bytes: an overlong network prompt may still
		// be followed by a bare command. Remember where in the prompt the cut
		// fell so the anchor survives (see promptStub).
		s.promptTail = true
		s.promptTailInMode = s.promptTailInMode || bytes.IndexByte(s.carry[:cut], '(') >= 0
		s.emittedAny = true
		s.prevWordChar = isWordByte(s.carry[cut-1])
		s.shiftCarry(cut)
		return nil
	}
	if splitsPending {
		// The final cut separates a pending keyword from what follows. Mask the rest of the row so its value cannot leak.
		if _, err := out.Write([]byte("[SECRET_REDACTED]")); err != nil {
			return err
		}
		s.emittedAny = true
		s.canAnchor = false
		s.canAcceptPrompt = false
		s.prevWordChar = false
		s.clearCarry()
		s.mode = streamDiscardingRow
		return nil
	}
	s.updateAnchorOnEmit(s.carry[:cut])
	s.emittedAny = true
	s.prevWordChar = isWordByte(s.carry[cut-1])
	s.shiftCarry(cut)
	return nil
}

// overflowCut chooses a cut index <= len(carry)-tailBytes (or advanced past a
// match starting at index 0) that avoids splitting UTF-8 runes, AKIA keys,
// AWS secret assignments, PEM BEGIN markers, streaming keywords, or complete
// unanchored secret matches. splitsPending reports that all candidates were
// pending and the final cut leaves a pending keyword behind.
func (s *lineStreamRedactor) overflowCut(carry []byte) (int, bool) {
	var cut int
	limit := len(carry) - s.tailLimit()
	if limit <= 0 {
		limit = len(carry) / 2
	}
	var pendingBuffer [pendingTokenWindow]pendingCutCandidate
	pendingCandidates := pendingBuffer[:0]
	lastSingle := bytes.LastIndexByte(carry[:limit], '\'')
	singleOpen := isOpenSQLQuoteAt(carry, lastSingle)
	lastDouble := bytes.LastIndexByte(carry[:limit], '"')
	doubleOpen := isOpenNWQuoteAt(carry, lastDouble)
	for i := limit - 1; i >= 0; i-- {
		if !isASCIIWhitespace(carry[i]) || (i+1 < limit && isASCIIWhitespace(carry[i+1])) {
			continue
		}
		cand := i + 1
		if lastSingle >= cand {
			lastSingle = bytes.LastIndexByte(carry[:cand], '\'')
			singleOpen = isOpenSQLQuoteAt(carry, lastSingle)
		}
		if singleOpen {
			i = lastSingle
			continue
		}
		if lastDouble >= cand {
			lastDouble = bytes.LastIndexByte(carry[:cand], '"')
			doubleOpen = isOpenNWQuoteAt(carry, lastDouble)
		}
		if doubleOpen {
			i = lastDouble
			continue
		}
		start, pending := pendingKeywordStart(carry[:cand])
		if !pending {
			cut = cand
			break
		}
		pendingCandidates = append(pendingCandidates, pendingCutCandidate{start, cand})
	}
	forced := cut == 0
	if forced {
		cut = limit
		for cut > 0 && !utf8.RuneStart(carry[cut]) {
			cut--
		}
	}
	if akiaStart := max(0, cut-19); cut > akiaStart {
		akiaEnd := min(len(carry), cut+len("AKIA")-1)
		if idx := bytes.LastIndex(carry[akiaStart:akiaEnd], []byte("AKIA")); idx >= 0 && akiaStart+idx > 0 && akiaStart+idx < cut {
			cut = akiaStart + idx
		}
	}
	if awsStart := max(0, cut-64); cut > awsStart {
		if loc := awsSecretHeadRe.FindIndex(carry[awsStart:cut]); loc != nil && awsStart+loc[0] > 0 {
			cut = awsStart + loc[0]
		}
	}
	if pemStart := max(0, cut-pemBeginLookahead); cut > pemStart {
		pemEnd := min(len(carry), cut+len(pemBeginMarker)-1)
		if idx := bytes.LastIndex(carry[pemStart:pemEnd], pemBeginMarker); idx >= 0 && pemStart+idx > 0 && pemStart+idx < cut {
			cut = pemStart + idx
		}
	}
	cut, matches := avoidStraddlingMatches(carry, cut)
	if cut <= 0 {
		cut = limit
		for cut > 1 && !utf8.RuneStart(carry[cut]) {
			cut--
		}
	}
	return cut, forced && splitsPendingAtCut(cut, pendingCandidates, matches)
}

type pendingCutCandidate struct {
	start int
	end   int
}

func splitsPendingAtCut(cut int, pending []pendingCutCandidate, matches [][2]int) bool {
	var completed map[int]int
	for _, cand := range pending {
		if cand.start >= cut {
			continue
		}
		if cand.start < 0 || cand.end >= cut {
			return true
		}
		// A cut can advance to the end of a complete match. That match
		// resolves the pending candidate if it includes the value on the
		// emitted side of the cut.
		if completed == nil {
			completed = make(map[int]int)
			for _, m := range matches {
				if m[1] <= cut {
					completed[m[0]] = max(completed[m[0]], m[1])
				}
			}
		}
		if completed[cand.start] <= cand.end {
			return true
		}
	}
	return false
}

// avoidStraddlingMatches adjusts an overflow cut so it never splits a pending
// keyword at the end of carry, a streaming keyword straddling cut, or any
// complete unanchored secret match. It backs up to a match/keyword start when
// > 0, or advances to the match end when a straddling match begins at index 0.
// It also returns the complete matches for pending-cut validation.
func avoidStraddlingMatches(carry []byte, cut int) (int, [][2]int) {
	if cut <= 0 {
		return cut, nil
	}
	if len(carry) > 0 && isASCIIWhitespace(carry[len(carry)-1]) {
		tail := pendingTokenTail(carry, pendingTokenWindow)
		tailStart := len(carry) - len(tail)
		if scanStreamKeywords(tail) {
			if loc := pendingKeywordRe.FindIndex(tail); loc != nil && tailStart+loc[0] > 0 && tailStart+loc[0] < cut {
				cut = tailStart + loc[0]
			}
		}
	}
	var matches [][2]int
	if kw := scanRedactKeywords(carry); kw != 0 {
		for _, rule := range redactRules {
			if rule.anchored || kw&rule.gate == 0 {
				continue
			}
			for _, m := range rule.pattern.FindAllIndex(carry, -1) {
				matches = append(matches, [2]int{m[0], m[1]})
			}
		}
		for {
			backed := false
			for _, m := range matches {
				if m[0] > 0 && m[0] < cut && cut < m[1] {
					cut = m[0]
					backed = true
				}
			}
			if !backed {
				break
			}
		}
		for {
			advanced := false
			for _, m := range matches {
				if m[0] < cut && cut < m[1] {
					cut = m[1]
					advanced = true
				}
			}
			if !advanced {
				break
			}
		}
	}
	for {
		backed := false
		for _, kw := range streamKeywords {
			exact := kw == "AKIA" || kw == "-----BEGIN"
			start := max(1, cut-len(kw)+1)
			for pos := start; pos < cut && pos+len(kw) <= len(carry); pos++ {
				if hasPrefixFold(carry[pos:], kw, exact) {
					cut = pos
					backed = true
					break
				}
			}
		}
		if !backed {
			break
		}
	}
	return cut, matches
}
