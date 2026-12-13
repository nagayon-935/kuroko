package logger

import (
	"bytes"
	"io"
)

const (
	defaultRedactTailBytes = 4 << 10 // 4 KiB lookahead kept after a safe cut
	defaultMaxCarry        = 1 << 20 // 1 MiB carry cap before overflow fallback
	pemBeginLookahead      = len("-----BEGIN") + 64
	pemTailCap             = len("PRIVATE KEY-----") - 1
)

var (
	pemBeginMarker   = []byte("-----BEGIN")
	pemEndMarker     = []byte("-----END")
	pemPrivKeyMarker = []byte("PRIVATE KEY-----")

	pemStartedPlaceholder = []byte("[PEM PRIVATE KEY BLOCK STARTED - REDACTED]")
	pemDataPlaceholder    = []byte("[PEM PRIVATE KEY DATA - REDACTED]")
	pemEndedPlaceholder   = []byte("[PEM PRIVATE KEY BLOCK ENDED - REDACTED]")
)

type streamMode uint8

const (
	streamNormal streamMode = iota
	streamDiscardingValue
	streamDiscardingRow
	streamPEM
)

type openSecret struct {
	keywordStart     int
	valueStart       int
	placeholder      []byte
	stopQuote        byte
	consumeStopQuote bool
	stopOnWS         bool
	stopAnyQuote     bool
	discardRow       bool
	skipLeadingWS    bool
	bearer           bool
}

// streamRowState holds per-row mutable fields zeroed cleanly on resetForNewRow.
type streamRowState struct {
	started         bool
	emittedAny      bool
	canAnchor       bool
	canAcceptPrompt bool
	// promptTail: an overflow cut fell inside a possible network prompt, so
	// the carry is the rest of it (see promptStub). promptTailInMode: the cut
	// fell inside the parenthesised mode.
	promptTail       bool
	promptTailInMode bool
	// promptTailPure caches whether the carry is still only prompt bytes
	// (set by couldStillAnchor for the current carry).
	promptTailPure bool
	prevWordChar   bool
	inSingle       bool
	inDouble       bool
	prevPendingWS  bool
	scanPos        int

	mode                 streamMode
	discardStopQuote     byte
	discardConsumeQuote  bool
	discardStopWS        bool
	discardStopAnyQuote  bool
	discardSkipLeadingWS bool
	discardBearer        bool
	discardBearerEq      bool

	pemInherited   bool
	rowSawPEMBegin bool
	pemSawBegin    bool
	pemInhBegin    bool
	pemSawEnd      bool
	pemEnded       bool
	pemHadPriv     bool
	pemTail        [pemTailCap]byte
	pemTailLen     int
}

// lineStreamRedactor masks credentials in a single spilled/long row streamed
// in bounded chunks, sharing PEM state with its parent redactor.
type lineStreamRedactor struct {
	r *redactor

	// Injectable thresholds (0 selects the package default).
	tailBytes int
	maxCarry  int

	carry []byte
	streamRowState
}

func newLineStreamRedactor(r *redactor) *lineStreamRedactor {
	return &lineStreamRedactor{r: r}
}

func (s *lineStreamRedactor) tailLimit() int {
	if s.tailBytes > 0 {
		return s.tailBytes
	}
	return defaultRedactTailBytes
}

func (s *lineStreamRedactor) maxCarryLimit() int {
	if s.maxCarry > 0 {
		return s.maxCarry
	}
	return defaultMaxCarry
}

func (s *lineStreamRedactor) resetForNewRow() {
	if cap(s.carry) > maxRecycledScratchCap {
		s.carry = nil
	} else {
		s.carry = s.carry[:0]
	}
	s.streamRowState = streamRowState{}
}

// beginRow initializes per-row streaming state, inheriting PEM block state
// from the shared redactor if active.
func (s *lineStreamRedactor) beginRow() {
	s.resetForNewRow()
	s.started = true
	s.canAnchor = true
	s.canAcceptPrompt = true
	if s.r.inPEMBlock {
		s.mode = streamPEM
		s.pemInherited = true
		s.canAnchor = false
		s.canAcceptPrompt = false
	}
}

func (s *lineStreamRedactor) write(out io.Writer, chunk []byte) error {
	if !s.started {
		s.beginRow()
	}
	for len(chunk) > 0 {
		switch s.mode {
		case streamDiscardingRow:
			return nil
		case streamPEM:
			s.feedPEM(chunk)
			return nil
		case streamDiscardingValue:
			rest, done := s.consumeDiscardedValue(chunk)
			if !done {
				return nil
			}
			s.mode = streamNormal
			s.prevWordChar = false
			chunk = rest
		case streamNormal:
			step := max(s.maxCarryLimit()/2, s.tailLimit())
			if step < 1 {
				step = 64
			}
			n := min(len(chunk), step)
			s.carry = append(s.carry, chunk[:n]...)
			chunk = chunk[n:]
			if err := s.processCarry(out); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *lineStreamRedactor) end(out io.Writer) error {
	defer s.resetForNewRow()
	if !s.started {
		return nil
	}
	switch s.mode {
	case streamDiscardingRow, streamDiscardingValue:
		return nil
	case streamPEM:
		return s.finishPEM(out)
	case streamNormal:
		if len(s.carry) == 0 {
			return nil
		}
		if !s.emittedAny {
			_, err := out.Write(s.r.redact(s.carry))
			return err
		}
		chunk := s.redactMidRow(s.carry)
		if s.canAnchor {
			if s.canAcceptPrompt {
				if s.promptTail {
					chunk = redactBareSecret(s.withPromptStub(chunk))[len(s.promptStub()):]
				} else {
					chunk = redactBareSecret(chunk)
				}
			} else if nwBareSecretPattern.Match(chunk) {
				chunk = redactSubmatch(chunk, nwBareSecretPattern, 1, []byte("[SECRET_REDACTED]"))
			}
		}
		_, err := out.Write(chunk)
		return err
	}
	return nil
}

func (s *lineStreamRedactor) processCarry(out io.Writer) error {
	// 1. Inline PEM BEGIN detection (always checked first).
	if s.rowSawPEMBegin {
		if privIdx := bytes.Index(s.carry, pemPrivKeyMarker); privIdx >= 0 {
			if privIdx > 0 {
				if _, err := out.Write(s.redactMidRow(s.carry[:privIdx])); err != nil {
					return err
				}
			}
			s.mode = streamPEM
			s.pemSawBegin = true
			s.pemInherited = false
			s.canAnchor = false
			s.canAcceptPrompt = false
			s.feedPEM(s.carry[privIdx:])
			s.clearCarry()
			return nil
		}
	}
	if beginIdx := bytes.Index(s.carry, pemBeginMarker); beginIdx >= 0 {
		if bytes.Contains(s.carry[beginIdx:], pemPrivKeyMarker) {
			if s.emittedAny && beginIdx > 0 {
				if _, err := out.Write(s.redactMidRow(s.carry[:beginIdx])); err != nil {
					return err
				}
			}
			s.mode = streamPEM
			s.pemSawBegin = true
			s.pemInherited = false
			s.canAnchor = false
			s.canAcceptPrompt = false
			s.feedPEM(s.carry[beginIdx:])
			s.clearCarry()
			return nil
		}
		if len(s.carry) < s.maxCarryLimit() || len(s.carry)-beginIdx < pemBeginLookahead {
			return nil
		}
		s.rowSawPEMBegin = true
	}

	holdAnchored := s.couldStillAnchor()

	// 2. Fast path: no keywords, no non-ASCII, and cannot match anchored bare rule.
	if !holdAnchored && !scanStreamKeywords(s.carry) {
		keep := maxKeywordLen + 1
		if len(s.carry) > keep {
			cut := len(s.carry) - keep
			if _, err := out.Write(s.carry[:cut]); err != nil {
				return err
			}
			s.emittedAny = true
			s.canAnchor = false
			s.canAcceptPrompt = false
			s.prevWordChar = isWordByte(s.carry[cut-1])
			s.shiftCarry(cut)
		}
		return nil
	}

	// 3. Safe cut: ASCII whitespace outside quotes, not ending with a pending
	// keyword, with at least tailBytes of lookahead remaining.
	tail := s.tailLimit()
	if !holdAnchored && len(s.carry) > tail {
		limit := len(s.carry) - tail
		startPos := s.scanPos
		if s.prevPendingWS {
			for startPos < limit && isASCIIWhitespace(s.carry[startPos]) {
				startPos++
			}
			if startPos < limit {
				s.prevPendingWS = false
			}
		}
		for i := s.scanPos; i < limit; i++ {
			switch s.carry[i] {
			case '\'':
				s.inSingle = !s.inSingle
			case '"':
				s.inDouble = !s.inDouble
			}
		}
		// Walk backwards from limit-1 to find the rightmost safe cut in
		// [startPos, limit), checking endsWithPendingKeywordTail only at the
		// end of each whitespace run and stopping at the first safe cut.
		inSingle, inDouble := s.inSingle, s.inDouble
		cut := 0
		lastSingle, singleOpen := -2, false
		lastDouble, doubleOpen := -2, false
	search:
		for i := limit - 1; i >= startPos; i-- {
			b := s.carry[i]
			switch b {
			case '\'':
				inSingle = !inSingle
			case '"':
				inDouble = !inDouble
			default:
				if isASCIIWhitespace(b) && !inSingle && !inDouble && (i+1 == limit || !isASCIIWhitespace(s.carry[i+1])) {
					cand := i + 1
					if lastSingle == -2 || lastSingle >= cand {
						lastSingle = bytes.LastIndexByte(s.carry[:cand], '\'')
						singleOpen = isOpenSQLQuoteAt(s.carry, lastSingle)
					}
					if singleOpen {
						continue
					}
					if lastDouble == -2 || lastDouble >= cand {
						lastDouble = bytes.LastIndexByte(s.carry[:cand], '"')
						doubleOpen = isOpenNWQuoteAt(s.carry, lastDouble)
					}
					if doubleOpen {
						continue
					}
					if !endsWithPendingKeywordTail(s.carry[:cand]) {
						cut = cand
						break search
					}
				}
			}
		}
		s.scanPos = limit
		if cut > 0 {
			if _, err := out.Write(s.redactMidRow(s.carry[:cut])); err != nil {
				return err
			}
			s.emittedAny = true
			s.canAnchor = false
			s.canAcceptPrompt = false
			s.prevWordChar = false
			s.shiftCarry(cut)
			return nil
		}
		if limit > 0 && isASCIIWhitespace(s.carry[limit-1]) && !s.inSingle && !s.inDouble {
			s.prevPendingWS = true
		} else {
			s.prevPendingWS = false
		}
	}

	// 4. Overflow fallback when carry reaches maxCarry with no safe cut.
	if len(s.carry) < s.maxCarryLimit() {
		return nil
	}
	return s.handleOverflow(out)
}

func (s *lineStreamRedactor) clearCarry() {
	s.carry = s.carry[:0]
	s.resetScanState()
}

func (s *lineStreamRedactor) shiftCarry(cut int) {
	n := copy(s.carry, s.carry[cut:])
	s.carry = s.carry[:n]
	s.resetScanState()
}

func (s *lineStreamRedactor) resetScanState() {
	s.scanPos = 0
	s.inSingle = false
	s.inDouble = false
	s.prevPendingWS = false
}

// redactMidRow runs the unanchored redaction rules on chunk, prepending a
// sentinel word byte when the previous emitted byte was a word character so
// \b-anchored keyword patterns cannot falsely fire at index 0.
func (s *lineStreamRedactor) redactMidRow(chunk []byte) []byte {
	if !s.prevWordChar || len(chunk) == 0 || !isWordByte(chunk[0]) {
		return s.r.redactUnanchored(chunk)
	}
	buf := make([]byte, len(chunk)+1)
	buf[0] = '_'
	copy(buf[1:], chunk)
	out := s.r.redactUnanchored(buf)
	if len(out) > 0 && out[0] == '_' {
		return out[1:]
	}
	return out
}
