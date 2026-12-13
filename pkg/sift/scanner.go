package sift

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type frameKind uint8

const (
	frameObject frameKind = iota
	frameArray
)

type parseState uint8

const (
	stateObjKeyOrEnd parseState = iota
	stateObjKeyAfterComma
	stateObjValue
	stateObjCommaOrEnd
	stateArrValueOrEnd
	stateArrValueAfterComma
	stateArrCommaOrEnd
)

type containerFrame struct {
	kind           frameKind
	prefix         string
	currentKeyPath string
	expect         parseState
}

// Extractor scans binary byte streams for embedded RFC 8259 JSON objects/arrays
// and extracts canonical key paths with bounded memory and linear-time guarantees.
type Extractor struct {
	opts Options
}

// NewExtractor constructs an Extractor with normalized configuration options.
func NewExtractor(opts Options) *Extractor {
	return &Extractor{opts: normalizeOptions(opts)}
}

// Extract scans r using DefaultOptions.
func Extract(ctx context.Context, r io.Reader) (*Result, error) {
	return NewExtractor(DefaultOptions()).Extract(ctx, r)
}

// ExtractBytes scans an in-memory byte slice using DefaultOptions.
func ExtractBytes(ctx context.Context, data []byte) (*Result, error) {
	return NewExtractor(DefaultOptions()).ExtractBytes(ctx, data)
}

// ExtractBytes scans an in-memory byte slice using the Extractor's options.
func (e *Extractor) ExtractBytes(ctx context.Context, data []byte) (*Result, error) {
	return e.Extract(ctx, bytes.NewReader(data))
}

// Extract streams bytes from r, carving valid JSON documents and recording
// extracted keys and structured diagnostics.
func (e *Extractor) Extract(ctx context.Context, r io.Reader) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil {
		return nil, fmt.Errorf("sift: reader must not be nil")
	}

	opts := e.opts
	win := newByteWindow(r, opts.ReadBufferSize, opts.MaxRewindBytes)

	res := &Result{
		Keys:        []string{},
		FlatKeys:    []string{},
		Documents:   []Document{},
		Diagnostics: []Diagnostic{},
	}
	globalPaths := newKeySet()
	globalFlat := newKeySet()
	scratch := &parserScratch{
		docKeys: newKeySet(),
		docFlat: newKeySet(),
		stack:   make([]containerFrame, 0, 16),
	}

	var lastProgressBytes int64
	var bytesSinceCtxCheck int64
	docsFound := 0

	reportProgress := func(force bool) {
		if opts.OnProgress == nil {
			return
		}
		read := win.TotalRead()
		if force && read > lastProgressBytes {
			lastProgressBytes = read
			opts.OnProgress(read, docsFound)
			return
		}
		if read-lastProgressBytes >= opts.ProgressInterval {
			lastProgressBytes = read
			opts.OnProgress(read, docsFound)
		}
	}

	finalize := func() {
		res.Keys = globalPaths.Items()
		res.FlatKeys = globalFlat.Items()
		res.Stats.BytesProcessed = win.TotalRead()
		res.Stats.DocumentsFound = docsFound
		res.Stats.DiagnosticsCount = len(res.Diagnostics)
		res.Stats.RewindsPerformed = win.rewinds
		reportProgress(true)
	}

	for {
		if err := ctx.Err(); err != nil {
			finalize()
			return res, err
		}

		b, err := win.PeekByte()
		if err == io.EOF {
			break
		}
		if err != nil {
			finalize()
			return res, err
		}

		reportProgress(false)

		if b != '{' && b != '[' {
			_, _ = win.ReadByte()
			bytesSinceCtxCheck++
			if bytesSinceCtxCheck >= int64(opts.ReadBufferSize) {
				bytesSinceCtxCheck = 0
				if err := ctx.Err(); err != nil {
					finalize()
					return res, err
				}
			}
			continue
		}

		bytesSinceCtxCheck = 0
		startOffset := win.Offset()
		_, _ = win.ReadByte() // consume '{' or '['

		rootKind := frameObject
		if b == '[' {
			rootKind = frameArray
			win.Mark()
		}

		outcome := e.parseCandidate(ctx, win, startOffset, rootKind, scratch, reportProgress)
		win.ClearMark()

		if outcome.ctxErr != nil {
			finalize()
			return res, outcome.ctxErr
		}
		if outcome.readErr != nil {
			finalize()
			return res, outcome.readErr
		}
		if outcome.rewound {
			continue
		}

		if outcome.ok {
			if !outcome.hasObject {
				res.Stats.FalseStartsSkipped++
				continue
			}
			for _, k := range outcome.keys.list {
				globalPaths.Add(k)
			}
			for _, k := range outcome.flatKeys.list {
				globalFlat.Add(k)
			}
			docIdx := docsFound
			docsFound++
			if len(res.Documents) < opts.MaxDocuments {
				res.Documents = append(res.Documents, Document{
					Index:       docIdx,
					StartOffset: startOffset,
					EndOffset:   outcome.endOffset,
					Keys:        outcome.keys.Items(),
					FlatKeys:    outcome.flatKeys.Items(),
				})
			} else {
				res.Stats.SuppressedDocuments++
			}
			continue
		}

		if outcome.diag != nil {
			if outcome.plausibleJSON || (outcome.sawCandidateToken && outcome.diag.Code == DiagTruncatedJSON) || isGuardrailDiagnostic(outcome.diag.Code) {
				if len(res.Diagnostics) < opts.MaxDiagnostics {
					res.Diagnostics = append(res.Diagnostics, *outcome.diag)
				} else {
					res.Stats.SuppressedDiagnostics++
				}
			} else {
				res.Stats.FalseStartsSkipped++
			}
		} else {
			res.Stats.FalseStartsSkipped++
		}
	}

	if win.TotalRead() == 0 {
		res.Diagnostics = append(res.Diagnostics, Diagnostic{
			Code:           DiagEmptyPayload,
			Offset:         0,
			CandidateStart: -1,
			Message:        "payload is empty",
		})
	} else if docsFound == 0 && len(res.Diagnostics) == 0 {
		res.Diagnostics = append(res.Diagnostics, Diagnostic{
			Code:           DiagNoJSONFound,
			Offset:         win.TotalRead(),
			CandidateStart: -1,
			Message:        "no valid JSON documents found in binary payload",
		})
	}

	finalize()
	return res, nil
}

func isGuardrailDiagnostic(code DiagnosticCode) bool {
	switch code {
	case DiagDepthLimitExceeded, DiagKeyTooLarge, DiagStringTooLarge, DiagKeyLimitExceeded, DiagRewindBudgetExhausted:
		return true
	default:
		return false
	}
}

type parserScratch struct {
	docKeys *keySet
	docFlat *keySet
	stack   []containerFrame
	strBuf  strings.Builder
}

type candidateOutcome struct {
	ok                bool
	hasObject         bool
	plausibleJSON     bool
	sawCandidateToken bool
	rewound           bool
	endOffset         int64
	keys              *keySet
	flatKeys          *keySet
	diag              *Diagnostic
	readErr           error
	ctxErr            error
}

type parseFailure struct {
	code    DiagnosticCode
	offset  int64
	msg     string
	readErr error
	ctxErr  error
}

func (e *Extractor) parseCandidate(ctx context.Context, win *byteWindow, startOffset int64, rootKind frameKind, scratch *parserScratch, reportProgress func(force bool)) candidateOutcome {
	opts := e.opts

	// Fast-path rejection for binary false-starts like '{BB' or brace storms '{{{{'
	// before resetting scratch state or pushing frames.
	if rootKind == frameObject {
		if pf := skipWhitespace(win); pf != nil {
			if pf.readErr != nil {
				return candidateOutcome{readErr: pf.readErr}
			}
			return candidateOutcome{
				diag: &Diagnostic{
					Code:           pf.code,
					Offset:         pf.offset,
					CandidateStart: startOffset,
					Message:        pf.msg,
				},
			}
		}
		first, err := win.PeekByte()
		if err != nil {
			pf := peekFailure(win, err, "unexpected end of stream inside JSON object")
			if pf.readErr != nil {
				return candidateOutcome{readErr: pf.readErr}
			}
			return candidateOutcome{
				diag: &Diagnostic{
					Code:           pf.code,
					Offset:         pf.offset,
					CandidateStart: startOffset,
					Message:        pf.msg,
				},
			}
		}
		if first == '}' {
			_, _ = win.ReadByte()
			scratch.docKeys.Reset()
			scratch.docFlat.Reset()
			return candidateOutcome{
				ok:        true,
				hasObject: true,
				endOffset: win.Offset(),
				keys:      scratch.docKeys,
				flatKeys:  scratch.docFlat,
			}
		}
		if first != '"' {
			return candidateOutcome{}
		}
	}

	docKeys := scratch.docKeys
	docFlat := scratch.docFlat
	docKeys.Reset()
	docFlat.Reset()

	initExpect := stateObjKeyOrEnd
	initPrefix := ""
	hasObject := true
	if rootKind == frameArray {
		initExpect = stateArrValueOrEnd
		initPrefix = "[]"
		hasObject = false
	}

	stack := scratch.stack[:0]
	stack = append(stack, containerFrame{
		kind:   rootKind,
		prefix: initPrefix,
		expect: initExpect,
	})
	defer func() {
		scratch.stack = stack[:0]
	}()

	plausibleJSON := false
	sawCandidateToken := false
	firstInnerObjectOffset := int64(-1)
	var steps int

	failWith := func(pf parseFailure) candidateOutcome {
		if pf.ctxErr != nil {
			return candidateOutcome{ctxErr: pf.ctxErr}
		}
		if pf.readErr != nil {
			return candidateOutcome{readErr: pf.readErr}
		}
		if rootKind == frameArray && firstInnerObjectOffset > startOffset {
			if win.RewindTo(firstInnerObjectOffset) {
				return candidateOutcome{rewound: true}
			}
			if plausibleJSON {
				return candidateOutcome{
					plausibleJSON:     true,
					sawCandidateToken: sawCandidateToken,
					diag: &Diagnostic{
						Code:           DiagRewindBudgetExhausted,
						Offset:         pf.offset,
						CandidateStart: startOffset,
						Message:        fmt.Sprintf("failed to rewind to inner object at offset %d after array failure (%s)", firstInnerObjectOffset, pf.msg),
					},
				}
			}
		}
		if !plausibleJSON && !(sawCandidateToken && pf.code == DiagTruncatedJSON) && !isGuardrailDiagnostic(pf.code) {
			return candidateOutcome{}
		}
		return candidateOutcome{
			plausibleJSON:     plausibleJSON,
			sawCandidateToken: sawCandidateToken,
			diag: &Diagnostic{
				Code:           pf.code,
				Offset:         pf.offset,
				CandidateStart: startOffset,
				Message:        pf.msg,
			},
		}
	}

	finishContainer := func() (done bool) {
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			return true
		}
		parent := &stack[len(stack)-1]
		if parent.kind == frameObject {
			parent.expect = stateObjCommaOrEnd
		} else {
			parent.expect = stateArrCommaOrEnd
		}
		return false
	}

	for len(stack) > 0 {
		steps++
		if opts.OnProgress != nil {
			reportProgress(false)
		}
		if steps&0xFFF == 0 {
			if err := ctx.Err(); err != nil {
				return failWith(parseFailure{ctxErr: err})
			}
		}

		top := &stack[len(stack)-1]

		switch top.expect {
		case stateObjKeyOrEnd, stateObjKeyAfterComma:
			if pf := skipWhitespace(win); pf != nil {
				return failWith(*pf)
			}
			b, err := win.PeekByte()
			if err != nil {
				return failWith(peekFailure(win, err, "unexpected end of stream inside JSON object"))
			}
			if b == '}' && top.expect == stateObjKeyOrEnd {
				_, _ = win.ReadByte()
				if finishContainer() {
					return candidateOutcome{
						ok:        true,
						hasObject: hasObject,
						endOffset: win.Offset(),
						keys:      docKeys,
						flatKeys:  docFlat,
					}
				}
				continue
			}
			if b != '"' {
				return failWith(parseFailure{
					code:   DiagMalformedJSON,
					offset: win.Offset(),
					msg:    fmt.Sprintf("expected object key or '}', got 0x%02X", b),
				})
			}

			sawCandidateToken = true
			key, pf := readJSONString(win, true, opts.MaxKeyBytes, &scratch.strBuf)
			if pf != nil {
				return failWith(*pf)
			}

			if pf := skipWhitespace(win); pf != nil {
				return failWith(*pf)
			}
			colon, err := win.PeekByte()
			if err != nil {
				return failWith(peekFailure(win, err, "unexpected end of stream after object key"))
			}
			if colon != ':' {
				return failWith(parseFailure{
					code:   DiagMalformedJSON,
					offset: win.Offset(),
					msg:    fmt.Sprintf("expected ':' after object key, got 0x%02X", colon),
				})
			}
			_, _ = win.ReadByte() // consume ':'

			plausibleJSON = true
			keyPath := joinPath(top.prefix, key)
			if _, exists := docKeys.seen[keyPath]; !exists {
				if docKeys.Len() >= opts.MaxKeysPerDoc {
					return failWith(parseFailure{
						code:   DiagKeyLimitExceeded,
						offset: win.Offset(),
						msg:    fmt.Sprintf("document exceeded max key limit (%d)", opts.MaxKeysPerDoc),
					})
				}
				docKeys.Add(keyPath)
			}
			docFlat.Add(key)

			top.currentKeyPath = keyPath
			top.expect = stateObjValue

		case stateObjValue, stateArrValueOrEnd, stateArrValueAfterComma:
			if pf := skipWhitespace(win); pf != nil {
				return failWith(*pf)
			}
			b, err := win.PeekByte()
			if err != nil {
				return failWith(peekFailure(win, err, "unexpected end of stream expecting JSON value"))
			}
			if top.expect == stateArrValueOrEnd && b == ']' {
				_, _ = win.ReadByte()
				if finishContainer() {
					return candidateOutcome{
						ok:        true,
						hasObject: hasObject,
						endOffset: win.Offset(),
						keys:      docKeys,
						flatKeys:  docFlat,
					}
				}
				continue
			}

			valPath := top.prefix
			if top.kind == frameObject {
				valPath = top.currentKeyPath
			}

			switch b {
			case '{':
				if len(stack) >= opts.MaxDepth {
					return failWith(parseFailure{
						code:   DiagDepthLimitExceeded,
						offset: win.Offset(),
						msg:    fmt.Sprintf("JSON nesting depth exceeded max limit (%d)", opts.MaxDepth),
					})
				}
				if rootKind == frameArray && firstInnerObjectOffset < 0 {
					firstInnerObjectOffset = win.Offset()
				}
				hasObject = true
				_, _ = win.ReadByte()
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueObject)
				}
				stack = append(stack, containerFrame{
					kind:   frameObject,
					prefix: valPath,
					expect: stateObjKeyOrEnd,
				})

			case '[':
				if len(stack) >= opts.MaxDepth {
					return failWith(parseFailure{
						code:   DiagDepthLimitExceeded,
						offset: win.Offset(),
						msg:    fmt.Sprintf("JSON nesting depth exceeded max limit (%d)", opts.MaxDepth),
					})
				}
				_, _ = win.ReadByte()
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueArray)
				}
				stack = append(stack, containerFrame{
					kind:   frameArray,
					prefix: valPath + "[]",
					expect: stateArrValueOrEnd,
				})

			case '"':
				_, pf := readJSONString(win, false, opts.MaxStringBytes, &scratch.strBuf)
				if pf != nil {
					return failWith(*pf)
				}
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueString)
				}
				if top.kind == frameObject {
					top.expect = stateObjCommaOrEnd
				} else {
					top.expect = stateArrCommaOrEnd
				}

			case 't':
				if pf := skipLiteral(win, "true"); pf != nil {
					return failWith(*pf)
				}
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueBool)
				}
				if top.kind == frameObject {
					top.expect = stateObjCommaOrEnd
				} else {
					top.expect = stateArrCommaOrEnd
				}

			case 'f':
				if pf := skipLiteral(win, "false"); pf != nil {
					return failWith(*pf)
				}
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueBool)
				}
				if top.kind == frameObject {
					top.expect = stateObjCommaOrEnd
				} else {
					top.expect = stateArrCommaOrEnd
				}

			case 'n':
				if pf := skipLiteral(win, "null"); pf != nil {
					return failWith(*pf)
				}
				if opts.OnValue != nil {
					opts.OnValue(valPath, ValueNull)
				}
				if top.kind == frameObject {
					top.expect = stateObjCommaOrEnd
				} else {
					top.expect = stateArrCommaOrEnd
				}

			default:
				if b == '-' || (b >= '0' && b <= '9') {
					if pf := skipJSONNumber(win, opts.MaxNumberBytes); pf != nil {
						return failWith(*pf)
					}
					if opts.OnValue != nil {
						opts.OnValue(valPath, ValueNumber)
					}
					if top.kind == frameObject {
						top.expect = stateObjCommaOrEnd
					} else {
						top.expect = stateArrCommaOrEnd
					}
				} else {
					return failWith(parseFailure{
						code:   DiagMalformedJSON,
						offset: win.Offset(),
						msg:    fmt.Sprintf("unexpected byte 0x%02X where JSON value was expected", b),
					})
				}
			}

		case stateObjCommaOrEnd:
			if pf := skipWhitespace(win); pf != nil {
				return failWith(*pf)
			}
			b, err := win.PeekByte()
			if err != nil {
				return failWith(peekFailure(win, err, "unexpected end of stream inside JSON object"))
			}
			if b == ',' {
				_, _ = win.ReadByte()
				top.expect = stateObjKeyAfterComma
				continue
			}
			if b == '}' {
				_, _ = win.ReadByte()
				if finishContainer() {
					return candidateOutcome{
						ok:        true,
						hasObject: hasObject,
						endOffset: win.Offset(),
						keys:      docKeys,
						flatKeys:  docFlat,
					}
				}
				continue
			}
			return failWith(parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    fmt.Sprintf("expected ',' or '}' in JSON object, got 0x%02X", b),
			})

		case stateArrCommaOrEnd:
			if pf := skipWhitespace(win); pf != nil {
				return failWith(*pf)
			}
			b, err := win.PeekByte()
			if err != nil {
				return failWith(peekFailure(win, err, "unexpected end of stream inside JSON array"))
			}
			if b == ',' {
				_, _ = win.ReadByte()
				top.expect = stateArrValueAfterComma
				continue
			}
			if b == ']' {
				_, _ = win.ReadByte()
				if finishContainer() {
					return candidateOutcome{
						ok:        true,
						hasObject: hasObject,
						endOffset: win.Offset(),
						keys:      docKeys,
						flatKeys:  docFlat,
					}
				}
				continue
			}
			return failWith(parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    fmt.Sprintf("expected ',' or ']' in JSON array, got 0x%02X", b),
			})
		}
	}

	return candidateOutcome{
		ok:        true,
		hasObject: hasObject,
		endOffset: win.Offset(),
		keys:      docKeys,
		flatKeys:  docFlat,
	}
}

func peekFailure(win *byteWindow, err error, eofMsg string) parseFailure {
	if err == io.EOF {
		return parseFailure{
			code:   DiagTruncatedJSON,
			offset: win.Offset(),
			msg:    eofMsg,
		}
	}
	return parseFailure{
		offset:  win.Offset(),
		readErr: err,
	}
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func skipWhitespace(win *byteWindow) *parseFailure {
	for {
		b, err := win.PeekByte()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			pf := peekFailure(win, err, "")
			return &pf
		}
		if !isJSONWhitespace(b) {
			return nil
		}
		_, _ = win.ReadByte()
	}
}

func skipLiteral(win *byteWindow, lit string) *parseFailure {
	for i := 0; i < len(lit); i++ {
		b, err := win.PeekByte()
		if err != nil {
			pf := peekFailure(win, err, fmt.Sprintf("truncated literal %q", lit))
			return &pf
		}
		if b != lit[i] {
			return &parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    fmt.Sprintf("malformed literal %q: got 0x%02X", lit, b),
			}
		}
		_, _ = win.ReadByte()
	}
	return nil
}

func skipJSONNumber(win *byteWindow, maxBytes int64) *parseFailure {
	var count int64
	consume := func() (byte, *parseFailure) {
		if count >= maxBytes {
			return 0, &parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    fmt.Sprintf("number exceeded max length (%d bytes)", maxBytes),
			}
		}
		b, err := win.ReadByte()
		if err != nil {
			pf := peekFailure(win, err, "truncated JSON number")
			return 0, &pf
		}
		count++
		return b, nil
	}
	peek := func() (byte, bool, *parseFailure) {
		b, err := win.PeekByte()
		if err == io.EOF {
			return 0, true, nil
		}
		if err != nil {
			pf := peekFailure(win, err, "")
			return 0, false, &pf
		}
		return b, false, nil
	}

	b, eof, pf := peek()
	if pf != nil {
		return pf
	}
	if !eof && b == '-' {
		if _, pf := consume(); pf != nil {
			return pf
		}
		b, eof, pf = peek()
		if pf != nil {
			return pf
		}
		if eof {
			return &parseFailure{code: DiagTruncatedJSON, offset: win.Offset(), msg: "truncated number after '-'"}
		}
	}

	if b == '0' {
		if _, pf := consume(); pf != nil {
			return pf
		}
		next, nextEOF, pf := peek()
		if pf != nil {
			return pf
		}
		if !nextEOF && next >= '0' && next <= '9' {
			return &parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    "leading zero in JSON number",
			}
		}
	} else if b >= '1' && b <= '9' {
		for {
			if _, pf := consume(); pf != nil {
				return pf
			}
			next, nextEOF, pf := peek()
			if pf != nil {
				return pf
			}
			if nextEOF || next < '0' || next > '9' {
				break
			}
		}
	} else {
		return &parseFailure{
			code:   DiagMalformedJSON,
			offset: win.Offset(),
			msg:    fmt.Sprintf("expected digit in JSON number, got 0x%02X", b),
		}
	}

	// Optional fraction: .[0-9]+
	b, eof, pf = peek()
	if pf != nil {
		return pf
	}
	if !eof && b == '.' {
		if _, pf := consume(); pf != nil {
			return pf
		}
		d, dEOF, pf := peek()
		if pf != nil {
			return pf
		}
		if dEOF {
			return &parseFailure{code: DiagTruncatedJSON, offset: win.Offset(), msg: "truncated number after '.'"}
		}
		if d < '0' || d > '9' {
			return &parseFailure{code: DiagMalformedJSON, offset: win.Offset(), msg: "expected digit after '.' in JSON number"}
		}
		for {
			if _, pf := consume(); pf != nil {
				return pf
			}
			next, nextEOF, pf := peek()
			if pf != nil {
				return pf
			}
			if nextEOF || next < '0' || next > '9' {
				break
			}
		}
	}

	// Optional exponent: [eE][+-]?[0-9]+
	b, eof, pf = peek()
	if pf != nil {
		return pf
	}
	if !eof && (b == 'e' || b == 'E') {
		if _, pf := consume(); pf != nil {
			return pf
		}
		signOrDigit, sodEOF, pf := peek()
		if pf != nil {
			return pf
		}
		if sodEOF {
			return &parseFailure{code: DiagTruncatedJSON, offset: win.Offset(), msg: "truncated number exponent"}
		}
		if signOrDigit == '+' || signOrDigit == '-' {
			if _, pf := consume(); pf != nil {
				return pf
			}
			signOrDigit, sodEOF, pf = peek()
			if pf != nil {
				return pf
			}
			if sodEOF {
				return &parseFailure{code: DiagTruncatedJSON, offset: win.Offset(), msg: "truncated number exponent"}
			}
		}
		if signOrDigit < '0' || signOrDigit > '9' {
			return &parseFailure{code: DiagMalformedJSON, offset: win.Offset(), msg: "expected digit in JSON number exponent"}
		}
		for {
			if _, pf := consume(); pf != nil {
				return pf
			}
			next, nextEOF, pf := peek()
			if pf != nil {
				return pf
			}
			if nextEOF || next < '0' || next > '9' {
				break
			}
		}
	}

	return nil
}

func readJSONString(win *byteWindow, capture bool, maxBytes int64, buf *strings.Builder) (string, *parseFailure) {
	// Consume opening '"'
	_, err := win.ReadByte()
	if err != nil {
		pf := peekFailure(win, err, "unexpected end of stream opening JSON string")
		return "", &pf
	}

	if capture {
		buf.Reset()
	}

	var consumed int64
	var pendingHighSurrogate rune

	flushPendingSurrogate := func() {
		if capture && pendingHighSurrogate != 0 {
			buf.WriteRune(utf8.RuneError)
			pendingHighSurrogate = 0
		}
	}

	checkLimit := func(add int64) *parseFailure {
		consumed += add
		if consumed > maxBytes {
			code := DiagStringTooLarge
			kind := "string"
			if capture {
				code = DiagKeyTooLarge
				kind = "key"
			}
			return &parseFailure{
				code:   code,
				offset: win.Offset(),
				msg:    fmt.Sprintf("JSON %s exceeded max size (%d bytes)", kind, maxBytes),
			}
		}
		return nil
	}

	for {
		b, err := win.PeekByte()
		if err != nil {
			pf := peekFailure(win, err, "unterminated JSON string")
			return "", &pf
		}

		if b == '"' {
			_, _ = win.ReadByte()
			flushPendingSurrogate()
			if capture {
				return buf.String(), nil
			}
			return "", nil
		}

		if b < 0x20 {
			return "", &parseFailure{
				code:   DiagMalformedJSON,
				offset: win.Offset(),
				msg:    fmt.Sprintf("unescaped control byte 0x%02X in JSON string", b),
			}
		}

		if b == '\\' {
			if pf := checkLimit(1); pf != nil {
				return "", pf
			}
			_, _ = win.ReadByte()

			esc, err := win.PeekByte()
			if err != nil {
				pf := peekFailure(win, err, "unterminated escape sequence in JSON string")
				return "", &pf
			}

			switch esc {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				if pf := checkLimit(1); pf != nil {
					return "", pf
				}
				_, _ = win.ReadByte()
				if capture {
					flushPendingSurrogate()
					switch esc {
					case '"':
						buf.WriteByte('"')
					case '\\':
						buf.WriteByte('\\')
					case '/':
						buf.WriteByte('/')
					case 'b':
						buf.WriteByte('\b')
					case 'f':
						buf.WriteByte('\f')
					case 'n':
						buf.WriteByte('\n')
					case 'r':
						buf.WriteByte('\r')
					case 't':
						buf.WriteByte('\t')
					}
				}

			case 'u':
				if pf := checkLimit(1); pf != nil {
					return "", pf
				}
				_, _ = win.ReadByte()

				var val rune
				for range 4 {
					hx, err := win.PeekByte()
					if err != nil {
						pf := peekFailure(win, err, "truncated \\uXXXX escape in JSON string")
						return "", &pf
					}
					d, ok := hexDigit(hx)
					if !ok {
						return "", &parseFailure{
							code:   DiagMalformedJSON,
							offset: win.Offset(),
							msg:    fmt.Sprintf("invalid hex digit 0x%02X in \\uXXXX escape", hx),
						}
					}
					if pf := checkLimit(1); pf != nil {
						return "", pf
					}
					_, _ = win.ReadByte()
					val = (val << 4) | d
				}

				if capture {
					if pendingHighSurrogate != 0 {
						if val >= 0xDC00 && val <= 0xDFFF {
							buf.WriteRune(utf16.DecodeRune(pendingHighSurrogate, val))
							pendingHighSurrogate = 0
							continue
						}
						buf.WriteRune(utf8.RuneError)
						pendingHighSurrogate = 0
					}
					if val >= 0xD800 && val <= 0xDBFF {
						pendingHighSurrogate = val
					} else if val >= 0xDC00 && val <= 0xDFFF {
						buf.WriteRune(utf8.RuneError)
					} else {
						buf.WriteRune(val)
					}
				}

			default:
				return "", &parseFailure{
					code:   DiagMalformedJSON,
					offset: win.Offset(),
					msg:    fmt.Sprintf("invalid escape character 0x%02X in JSON string", esc),
				}
			}
			continue
		}

		if b < 0x80 {
			if pf := checkLimit(1); pf != nil {
				return "", pf
			}
			_, _ = win.ReadByte()
			if capture {
				flushPendingSurrogate()
				buf.WriteByte(b)
			}
			continue
		}

		// Multi-byte UTF-8 sequence validation (Peek-Before-Fail invariant).
		var seq [4]byte
		var seqLen int
		switch {
		case b >= 0xC2 && b <= 0xDF:
			seqLen = 2
		case b >= 0xE0 && b <= 0xEF:
			seqLen = 3
		case b >= 0xF0 && b <= 0xF4:
			seqLen = 4
		default:
			return "", &parseFailure{
				code:   DiagInvalidUTF8,
				offset: win.Offset(),
				msg:    fmt.Sprintf("invalid UTF-8 leading byte 0x%02X in JSON string", b),
			}
		}

		if pf := checkLimit(int64(seqLen)); pf != nil {
			return "", pf
		}
		_, _ = win.ReadByte()
		seq[0] = b

		b2, err := win.PeekByte()
		if err != nil {
			pf := peekFailure(win, err, "truncated UTF-8 sequence in JSON string")
			return "", &pf
		}
		if !validSecondUTF8Byte(b, b2) {
			return "", &parseFailure{
				code:   DiagInvalidUTF8,
				offset: win.Offset(),
				msg:    fmt.Sprintf("invalid UTF-8 continuation byte 0x%02X after 0x%02X", b2, b),
			}
		}
		_, _ = win.ReadByte()
		seq[1] = b2

		for i := 2; i < seqLen; i++ {
			bi, err := win.PeekByte()
			if err != nil {
				pf := peekFailure(win, err, "truncated UTF-8 sequence in JSON string")
				return "", &pf
			}
			if bi < 0x80 || bi > 0xBF {
				return "", &parseFailure{
					code:   DiagInvalidUTF8,
					offset: win.Offset(),
					msg:    fmt.Sprintf("invalid UTF-8 continuation byte 0x%02X", bi),
				}
			}
			_, _ = win.ReadByte()
			seq[i] = bi
		}

		if capture {
			flushPendingSurrogate()
			buf.Write(seq[:seqLen])
		}
	}
}

func validSecondUTF8Byte(b1, b2 byte) bool {
	switch b1 {
	case 0xE0:
		return b2 >= 0xA0 && b2 <= 0xBF
	case 0xED:
		return b2 >= 0x80 && b2 <= 0x9F
	case 0xF0:
		return b2 >= 0x90 && b2 <= 0xBF
	case 0xF4:
		return b2 >= 0x80 && b2 <= 0x8F
	default:
		return b2 >= 0x80 && b2 <= 0xBF
	}
}

func hexDigit(b byte) (rune, bool) {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0'), true
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10, true
	case b >= 'A' && b <= 'F':
		return rune(b-'A') + 10, true
	default:
		return 0, false
	}
}
