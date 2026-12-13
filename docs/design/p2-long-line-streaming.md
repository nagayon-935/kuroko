# P2: bounded memory for newline-free output (spill streaming)

Status: approved for implementation (revised from the Gemini draft after review).

## Problem

`internal/logger` keeps the whole current row in memory until LF. A 64 MiB
newline-free output (minified JSON, base64 dump) peaks at ~645 MiB heap, and
the grown buffers stay allocated for the rest of the session. Downstream,
`RedactTo` (notifier) reads a whole line with `ReadBytes`, and the viewer
converts the whole line to a string on every frame.

## Goals

- Logger heap growth is bounded (a few MiB) for any newline-free input length.
- Buffers grown by a long row are released after the row ends.
- Rows below the spill threshold produce output **byte-identical** to today
  (CR overwrite, RPROMPT gap cells, OSC 133, rowWindow redraw folding, prompt
  detection, redaction). Existing tests and fuzz targets must pass unchanged.
- Secret masking never gets weaker. Where streaming cannot reproduce the
  whole-line result, it must over-mask, never under-mask.

## Output policy

Policy A: a spilled row is written to the log as it arrives, with no
inserted newlines. The log stays faithful to the output.

## State model

`terminal` gets two row modes:

- **Buffered** (today's behavior): edits go to `lineBuffer`.
- **Spilled**: entered when `t.line.col >= t.colLimit()` after a put. The
  bytes of the row go straight to `rows.out` in bounded chunks.

`colLimit()` returns the `maxCols` field when it is non-zero and
`maxBufferedCols = 64 << 10` otherwise. Tests inject small values through
the field.

A progress bar that keeps returning with `\r` stays far below the threshold,
so it never spills.

## Step 1: release oversized scratch buffers (no behavior change)

- `lineBuffer.reset`: if `cap(cells) > maxRecycledLineCells` (4096), set
  `cells = nil`.
- `terminal`: after `commitLine` and `finish`, if
  `cap(lineScratch) > maxRecycledScratchCap` (8192), set `lineScratch = nil`.
- `promptTracker.lineCommitted`: apply the same release to `savedLine`,
  `rebuildBuf` and `markedPrompt` (the fields exist in `prompt.go`).

## Step 2: spill in the terminal

### beginSpill

1. `rows.flush()`, so earlier pending rows reach `rows.out` before this row.
   - Constraint (documented, accepted): rows flushed here can no longer be
     folded by a later cursor-up redraw. Spill implies a row of at least
     64 Ki columns, which no redraw-style TUI produces.
2. Render the row once and run `prompts.classify(raw)`. If it reports a
   command, write the command metadata line first. This mirrors
   `commitLine`, including its `flushAbove` reasoning.
3. Write the classified text: through the stream redactor when redaction is
   on, directly otherwise.
4. `line.reset()`, `prompts.lineCommitted()`, then set `spilled = true`.

### Input while spilled

- **Printable runes**: append their UTF-8 bytes to `spillBuf`. When
  `spillBuf` reaches `streamChunkSize`, write it out and reuse the buffer.
  - Rune decoding is unchanged. The B14 invalid-UTF-8 handling still applies.
- **`\n`**: call `finishSpill()`. It flushes `spillBuf` and the redactor
  tail, writes LF, clears `pendingCR` and `spilled`, and releases the
  oversized buffers.
- **`\r`**: set `pendingCR` (deferred, as today). Then look at the next byte:
  - `\n`: `finishSpill()`. This is the normal CRLF line end and must not
    produce a blank line.
  - Any other printable byte: `finishSpill()` (writes LF), then process that
    byte as the first byte of a new Buffered row.
    - The already-written text cannot be overwritten, so the overwrite is
      logged as a new row. This is documented as a deviation for spilled
      rows only.
  - ESC or another control byte: keep `pendingCR` and keep deciding on the
    next byte.
- **`\b`, CSI `C/D/K/P/@/X`**: no-op while spilled. The escape parser still
  consumes them, so no control bytes leak.
- **CSI `A/B/J`, `2J/3J`**: no-op while spilled. Rows were flushed in
  `beginSpill`.
- **OSC 133**: ignored while spilled. The prompt state was settled in
  `beginSpill`.
- **`flushAtPrompt`**: return early when spilled.
- **`finish()` at session end**: if spilled, call `finishSpill()`. This
  matches today's unterminated-row handling, which appends LF.

## Step 3: streaming redactor (redaction on)

Add a `lineStreamRedactor` in `redact.go` that shares the `redactor` state
(PEM). It exposes `write(out io.Writer, chunk []byte) error` and
`end(out io.Writer) error`, the latter at row end. Sizes are fields
defaulting to these constants, so tests can inject small values:

- `streamChunkSize = 64 KiB`
- `redactTailBytes = 4 KiB`
- `maxCarry = 1 MiB`

**Carry and safe cut.** Keep the unemitted text in a carry buffer. Emit
`redact(carry[:cut])` only at a *safe cut*. A safe cut is a position where
all of these hold:

- (a) it follows ASCII whitespace;
- (b) it is outside any `'…'` or `"…"` opened since the last emitted
  position (quote parity tracked incrementally);
- (c) the text before it, within the last 64 bytes, does not end with a
  keyword that is still waiting for its value: `Bearer`, `identified by`,
  any `nwKeywordSecretPattern` keyword, `secret`/`password`/`key` with an
  optional type such as `7` or `sha512`, or an `aws_secret_access_key=`
  style assignment.
- (d) at least `redactTailBytes` of lookahead remains after it.

Emit only the prefix before the cut.

**Fast path.** If `discarding` is false and `scanRedactKeywords(carry)`
reports no keyword and no non-ASCII bytes, emit everything except the last
`maxKeywordLen + 1` bytes. `maxKeywordLen` is computed from the keyword
table (≥ 21, `aws_secret_access_key`), not hard-coded to 16. The kept bytes
cover a keyword split across chunks.

**Overflow fallback.** If the carry reaches `maxCarry` with no safe cut:

- If a secret context is open (case (c), or an open quote after
  `identified by` or a keyword):
  - emit the text up to the start of the value;
  - emit the rule's placeholder once;
  - enter `discarding`: drop bytes until ASCII whitespace or the closing
    quote, then resume.
  - `discarding` is checked before the fast path.
- Otherwise the prefix cannot be part of any match: emit `redact` of all
  but `redactTailBytes`.

**Anchored rules.** `nwBareSecretPattern` matches only a whole row or,
since B5, the command after a recognized prompt. A spilled row can only
match it if the row is `[prompt]` + `password|secret|key` + an optional
type + one token at least 64 Ki long. Detect this at `beginSpill` from the
rendered head: SplitAnyPrompt, then the bare-pattern prefix up to the value.
If it matches, emit the prompt and keyword, emit `[SECRET_REDACTED]`, and
enter `discarding` until the row ends.

**PEM**

- **Inherited state.** If `redactor.inPEMBlock` is true at `beginSpill`,
  emit `[PEM PRIVATE KEY DATA - REDACTED]` once and drop the rest of the
  row. If an END marker (`-----END` … `PRIVATE KEY-----`) appears in the row,
  emit `[PEM PRIVATE KEY BLOCK ENDED - REDACTED]` instead at row end and clear
  `inPEMBlock`. This over-masks compared with `looksLikePEMBody`, which is
  allowed.
- **BEGIN in a spilled row.** Search with a lookahead of at least
  `len("-----BEGIN") + 64` bytes so a marker split across chunks is found.
  When `-----BEGIN` … `PRIVATE KEY-----` is found, emit the prefix before
  BEGIN. The whole-line function replaces the prefix too, but a prefix
  without secrets is safe to keep. Then:
  - emit `[PEM PRIVATE KEY BLOCK STARTED - REDACTED]`;
  - drop the rest of the row;
  - track END the same way;
  - leave `inPEMBlock` exactly as `redact` would for the next row.

**`end()`.** Flush the carry through `redact` (the whole-line rules), reset
`discarding`, and leave the PEM state for the following rows.

## Step 4: downstream

- **`RedactTo`**: read with `ReadSlice('\n')`. On `bufio.ErrBufferFull`,
  feed the chunk to `lineStreamRedactor`; at LF or EOF call `end`. Lines
  that fit the reader buffer keep calling `redact` directly, so their output
  is byte-identical to today.
- **`viewer.outputCell`**: before the string conversion, cut the byte slice
  at the first rune boundary where at least `width` display columns have
  accumulated. Use `textwidth.Rune`; skip `\r`; count control and `Cf`
  runes as one column, as `tui.Plain` maps them to a space. Then apply the
  existing `Plain` and `Fit`. The output must equal today's for every line.
- **No change needed**: `logsearch` (ReadSlice with a 1 MiB line cap) and
  `follow` (fixed 32 KiB copy).

## Phasing

- **Phase 1**: Step 1, Step 2 with spill enabled only when `redactor == nil`
  (redaction on keeps today's buffered behavior), and the `viewer.outputCell`
  part of Step 4.
- **Phase 2**: Step 3, spill with redaction on, and `RedactTo` streaming.

Redaction is a security boundary, so Phase 2 follows TDD: tests first.

## Tests

### Phase 1

- **Identity**: all existing logger tests and fuzz targets pass unchanged.
- **Spill boundaries** (`maxCols = 64`):
  - plain long row;
  - CRLF end with no blank line;
  - `\r` + overwrite inside a spilled row (the documented deviation);
  - a multibyte rune straddling the threshold and a chunk boundary (no
    U+FFFD);
  - `\b`, CSI K/2J/A while spilled (no panic, no control bytes);
  - session end while spilled;
  - pending rows plus a command prompt row that spills: order is earlier
    rows, then `# kuroko:cmd:`, then the row.
- **Progress bar**: 1 MiB of `\rprogress N%` never spills; only the last
  state is logged.
- **Memory**: 64 MiB newline-free input with redaction off; after
  `runtime.GC()`, `HeapInuse` growth is below 8 MiB during and after the
  row. A short row after it must not keep the large buffers. Report
  before/after numbers.
- **Viewer**: `outputCell` equivalence on random lines (`\r`, wide, control
  runes) against the old implementation.

### Phase 2

- **Equivalence fuzz**: with small injected sizes (`maxCols = 64`,
  `streamChunkSize = 64`, `redactTailBytes = 32`, `maxCarry = 256`), the
  streamed output equals `RedactText(whole row)` whenever every secret match
  is shorter than `maxCarry`. Use the legacy oracle as well.
- **Over-mask property**: for longer secrets the output contains no byte of
  the secret value. Cover `Bearer` with `~`, AKIA, `secret_key=`,
  `identified by '…'` with spaces, `enable secret`,
  `R1(config-line)#password 7 …`, PEM inline and inherited, and BEGIN
  split across chunks.
- **`RedactTo`**: identical output for normal-length lines; bounded memory
  for a 64 MiB single line.
- **Memory**: the 64 MiB tests repeated with redaction on.

## Verification commands

```
go test -race -count=1 ./...
go test ./internal/logger -run '^$' -fuzz <each Fuzz target> -fuzztime 30s
go test ./internal/viewer -run '^$' -fuzz FuzzOutputLinesEquivalence -fuzztime 30s
go test ./internal/logger -run '^$' -bench LongNewlineFree -benchmem
make lint && gofmt -l .
```
