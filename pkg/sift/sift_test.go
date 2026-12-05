package sift

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	cleaned := strings.NewReplacer(" ", "", "\n", "", "\t", "", "\r", "").Replace(s)
	b, err := hex.DecodeString(cleaned)
	if err != nil {
		t.Fatalf("invalid hex: %v", err)
	}
	return b
}

func TestSamplePayloadsFromProposal(t *testing.T) {
	tests := []struct {
		name              string
		hexPayload        string
		wantPaths         []string
		wantFlat          []string
		wantDocs          int
		wantStart         int64
		wantEnd           int64
		wantMinFalseStart int
	}{
		{
			name:       "Payload A",
			hexPayload: "DE AD BE EF 01 00 00 12 9C 41 F3 07 7B 22 6F 72 64 65 72 49 64 22 3A 22 41 31 42 32 2D 39 46 22 7D 00 00 FF FF C8 33",
			wantPaths:  []string{"orderId"},
			wantFlat:   []string{"orderId"},
			wantDocs:   1,
			wantStart:  12,
			wantEnd:    33,
		},
		{
			name:       "Payload B",
			hexPayload: "CA FE BA BE 02 00 00 3B 11 E0 7B 22 73 6B 75 22 3A 22 58 2D 31 30 30 22 2C 22 71 74 79 22 3A 35 2C 22 77 61 72 65 68 6F 75 73 65 22 3A 7B 22 7A 6F 6E 65 22 3A 22 43 34 22 7D 7D 0D 0A 00 00 7A 7A",
			wantPaths:  []string{"sku", "qty", "warehouse", "warehouse.zone"},
			wantFlat:   []string{"sku", "qty", "warehouse", "zone"},
			wantDocs:   1,
			wantStart:  10,
			wantEnd:    59,
		},
		{
			name:              "Payload C",
			hexPayload:        "17 03 03 00 7B 42 42 00 E1 7B 22 6E 6F 74 65 22 3A 22 75 73 65 20 7B 20 77 69 74 68 20 63 61 72 65 22 2C 22 73 74 61 74 75 73 22 3A 22 6F 6B 22 7D 00 04 D2 00",
			wantPaths:         []string{"note", "status"},
			wantFlat:          []string{"note", "status"},
			wantDocs:          1,
			wantStart:         9,
			wantEnd:           49,
			wantMinFalseStart: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := mustDecodeHex(t, tc.hexPayload)

			// Verify both direct slice extraction and 1-byte chunked streaming.
			for _, oneByte := range []bool{false, true} {
				var res *Result
				var err error
				if oneByte {
					res, err = Extract(t.Context(), iotest.OneByteReader(bytes.NewReader(data)))
				} else {
					res, err = ExtractBytes(t.Context(), data)
				}
				if err != nil {
					t.Fatalf("oneByte=%v: unexpected error: %v", oneByte, err)
				}
				if !slices.Equal(res.Keys, tc.wantPaths) {
					t.Errorf("oneByte=%v: Keys = %v, want %v", oneByte, res.Keys, tc.wantPaths)
				}
				if !slices.Equal(res.FlatKeys, tc.wantFlat) {
					t.Errorf("oneByte=%v: FlatKeys = %v, want %v", oneByte, res.FlatKeys, tc.wantFlat)
				}
				if !slices.Equal(res.KeysWithFormat(KeyFormatPaths), tc.wantPaths) {
					t.Errorf("KeysWithFormat(paths) mismatch")
				}
				if !slices.Equal(res.KeysWithFormat(KeyFormatFlat), tc.wantFlat) {
					t.Errorf("KeysWithFormat(flat) mismatch")
				}
				if len(res.Documents) != tc.wantDocs {
					t.Fatalf("oneByte=%v: len(Documents) = %d, want %d", oneByte, len(res.Documents), tc.wantDocs)
				}
				doc := res.Documents[0]
				if doc.StartOffset != tc.wantStart || doc.EndOffset != tc.wantEnd {
					t.Errorf("doc offsets = [%d, %d), want [%d, %d)", doc.StartOffset, doc.EndOffset, tc.wantStart, tc.wantEnd)
				}
				if len(res.Diagnostics) != 0 {
					t.Errorf("Diagnostics = %+v, want empty", res.Diagnostics)
				}
				if res.Stats.FalseStartsSkipped < tc.wantMinFalseStart {
					t.Errorf("FalseStartsSkipped = %d, want >= %d", res.Stats.FalseStartsSkipped, tc.wantMinFalseStart)
				}
				if res.Stats.BytesProcessed != int64(len(data)) {
					t.Errorf("BytesProcessed = %d, want %d", res.Stats.BytesProcessed, len(data))
				}
			}
		})
	}
}

func TestWellFormedStructures(t *testing.T) {
	tests := []struct {
		name      string
		payload   []byte
		wantPaths []string
		wantFlat  []string
		wantDocs  int
	}{
		{
			name:      "multiple embedded documents",
			payload:   []byte("\x00\x01{\"a\":1}\xff\xfe{\"b\":{\"c\":2},\"a\":3}\x00"),
			wantPaths: []string{"a", "b", "b.c"},
			wantFlat:  []string{"a", "b", "c"},
			wantDocs:  2,
		},
		{
			name:      "array of objects",
			payload:   []byte(`{"items":[{"sku":"A"},{"qty":2}]}`),
			wantPaths: []string{"items", "items[].sku", "items[].qty"},
			wantFlat:  []string{"items", "sku", "qty"},
			wantDocs:  1,
		},
		{
			name:      "nested 2D array",
			payload:   []byte(`{"grid":[[{"x":1}]]}`),
			wantPaths: []string{"grid", "grid[][].x"},
			wantFlat:  []string{"grid", "x"},
			wantDocs:  1,
		},
		{
			name:      "root array of objects",
			payload:   []byte("\xde\xad[{\"id\":1},{\"name\":\"x\"}]\xbe\xef"),
			wantPaths: []string{"[].id", "[].name"},
			wantFlat:  []string{"id", "name"},
			wantDocs:  1,
		},
		{
			name:      "empty object",
			payload:   []byte("\x00{}\x00"),
			wantPaths: []string{},
			wantFlat:  []string{},
			wantDocs:  1,
		},
		{
			name:      "keys with dots brackets and empty string avoid collision",
			payload:   []byte(`{"a.b":1,"a":{"b":2},"x[0]":3,"":4}`),
			wantPaths: []string{`["a.b"]`, "a", "a.b", `["x[0]"]`, `[""]`},
			wantFlat:  []string{"a.b", "a", "b", "x[0]", ""},
			wantDocs:  1,
		},
		{
			name:      "escaped quotes backslashes and UTF-16 surrogate pairs",
			payload:   []byte(`{"k\"\\\/\b\f\n\r\t":true,"\uD83D\uDE00":"smile","unpaired\uD83D":"ok"}`),
			wantPaths: []string{`["k\"\\/\b\f\n\r\t"]`, "😀", "unpaired\uFFFD"},
			wantFlat:  []string{"k\"\\/\b\f\n\r\t", "😀", "unpaired\uFFFD"},
			wantDocs:  1,
		},
		{
			name:      "all scalar types and scientific notation",
			payload:   []byte(`{"s":"v","i":0,"neg":-123,"f":3.1415,"exp":1e-5,"expPlus":2E+10,"bt":true,"bf":false,"n":null}`),
			wantPaths: []string{"s", "i", "neg", "f", "exp", "expPlus", "bt", "bf", "n"},
			wantFlat:  []string{"s", "i", "neg", "f", "exp", "expPlus", "bt", "bf", "n"},
			wantDocs:  1,
		},
		{
			name:      "stray opening bracket before valid object",
			payload:   []byte("\x00[{\"orderId\":\"1\"}\x00"),
			wantPaths: []string{"orderId"},
			wantFlat:  []string{"orderId"},
			wantDocs:  1,
		},
		{
			name:      "stray braces before valid object",
			payload:   []byte("{{{{\"ok\":true}"),
			wantPaths: []string{"ok"},
			wantFlat:  []string{"ok"},
			wantDocs:  1,
		},
		{
			name:      "UTF-8 multi-byte keys and values",
			payload:   []byte("{\"café\":\"☕\",\"日本語\":\"テスト\",\"emoji_🚀\":1}"),
			wantPaths: []string{"café", "日本語", "emoji_🚀"},
			wantFlat:  []string{"café", "日本語", "emoji_🚀"},
			wantDocs:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Extract(t.Context(), iotest.OneByteReader(bytes.NewReader(tc.payload)))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(res.Documents) != tc.wantDocs {
				t.Fatalf("len(Documents) = %d, want %d (diags=%+v)", len(res.Documents), tc.wantDocs, res.Diagnostics)
			}
			if !slices.Equal(res.Keys, tc.wantPaths) {
				t.Errorf("Keys = %#v, want %#v", res.Keys, tc.wantPaths)
			}
			if !slices.Equal(res.FlatKeys, tc.wantFlat) {
				t.Errorf("FlatKeys = %#v, want %#v", res.FlatKeys, tc.wantFlat)
			}
		})
	}
}

func TestEmptyAndPureBinaryPayloads(t *testing.T) {
	emptyRes, err := ExtractBytes(t.Context(), nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(emptyRes.Diagnostics) != 1 || emptyRes.Diagnostics[0].Code != DiagEmptyPayload {
		t.Fatalf("empty diagnostics = %+v, want DiagEmptyPayload", emptyRes.Diagnostics)
	}
	if emptyRes.Keys == nil || emptyRes.FlatKeys == nil || emptyRes.Documents == nil {
		t.Fatalf("expected non-nil slices on empty result")
	}

	binRes, err := ExtractBytes(t.Context(), []byte{0x00, 0x01, 0xFF, '[', ']', '[', '1', ']', '{'})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(binRes.Documents) != 0 {
		t.Fatalf("expected 0 docs for primitive arrays, got %d", len(binRes.Documents))
	}
	if len(binRes.Diagnostics) != 1 || binRes.Diagnostics[0].Code != DiagNoJSONFound {
		t.Fatalf("binary diagnostics = %+v, want DiagNoJSONFound", binRes.Diagnostics)
	}
}

func TestMalformedAndRecovery(t *testing.T) {
	tests := []struct {
		name     string
		payload  []byte
		wantKeys []string
		wantDocs int
		wantDiag DiagnosticCode
	}{
		{
			name:     "truncated mid-key",
			payload:  []byte(`{"ord`),
			wantKeys: []string{},
			wantDocs: 0,
			wantDiag: DiagTruncatedJSON,
		},
		{
			name:     "truncated mid-string value",
			payload:  []byte(`{"orderId":"abc`),
			wantKeys: []string{},
			wantDocs: 0,
			wantDiag: DiagTruncatedJSON,
		},
		{
			name:     "truncated mid-number",
			payload:  []byte(`{"qty":12.`),
			wantKeys: []string{},
			wantDocs: 0,
			wantDiag: DiagTruncatedJSON,
		},
		{
			name:     "truncated outer object containing complete inner object",
			payload:  []byte(`{"outer":{"inner":1}`),
			wantKeys: []string{},
			wantDocs: 0,
			wantDiag: DiagTruncatedJSON,
		},
		{
			name:     "mixed valid, truncated, and second valid doc",
			payload:  []byte("{\"first\":1}\x00{\"broken\":\"val\x00{\"second\":2}"),
			wantKeys: []string{"first", "second"},
			wantDocs: 2,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "trailing comma in object",
			payload:  []byte(`{"a":1,}{"b":2}`),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "trailing comma in array",
			payload:  []byte(`{"a":[1,]}{"b":2}`),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "leading zero in number",
			payload:  []byte(`{"a":01}{"b":2}`),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "unescaped control character in string",
			payload:  []byte("{\"a\":\"x\ny\"}{\"b\":2}"),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "invalid escape sequence",
			payload:  []byte(`{"a":"\q"}{"b":2}`),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagMalformedJSON,
		},
		{
			name:     "invalid UTF-8 leading byte",
			payload:  []byte("{\"a\":\"\xFF\"}{\"b\":2}"),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagInvalidUTF8,
		},
		{
			name:     "invalid UTF-8 continuation byte right before valid object",
			payload:  []byte("{\"a\":\"\xC2{\"b\":2}"),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: DiagInvalidUTF8,
		},
		{
			name:     "unquoted key rejected without swallowing next doc",
			payload:  []byte(`{unquoted:1}{"b":2}`),
			wantKeys: []string{"b"},
			wantDocs: 1,
			wantDiag: "", // false start on unquoted key
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Extract(t.Context(), iotest.OneByteReader(bytes.NewReader(tc.payload)))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !slices.Equal(res.Keys, tc.wantKeys) {
				t.Errorf("Keys = %v, want %v", res.Keys, tc.wantKeys)
			}
			if len(res.Documents) != tc.wantDocs {
				t.Errorf("len(Documents) = %d, want %d", len(res.Documents), tc.wantDocs)
			}
			if tc.wantDiag != "" {
				found := false
				for _, d := range res.Diagnostics {
					if d.Code == tc.wantDiag {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected diagnostic %q in %+v", tc.wantDiag, res.Diagnostics)
				}
			}
		})
	}
}

func TestHooksAndCancellation(t *testing.T) {
	var progressCalls int
	var lastBytes int64
	type observedVal struct {
		path string
		kind ValueKind
	}
	var vals []observedVal

	ext := NewExtractor(Options{
		ReadBufferSize:   8,
		ProgressInterval: 10,
		OnProgress: func(bytesRead int64, docsFound int) {
			progressCalls++
			lastBytes = bytesRead
		},
		OnValue: func(path string, kind ValueKind) {
			vals = append(vals, observedVal{path: path, kind: kind})
		},
	})

	payload := []byte(`{"s":"hi","n":42,"b":true,"z":null,"o":{"k":1},"a":[false]}`)
	res, err := ext.ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if progressCalls < 2 || lastBytes != int64(len(payload)) {
		t.Errorf("progressCalls=%d, lastBytes=%d (want %d)", progressCalls, lastBytes, len(payload))
	}
	if len(res.Documents) != 1 {
		t.Fatalf("expected 1 doc, got %d", len(res.Documents))
	}
	wantVals := []observedVal{
		{path: "s", kind: ValueString},
		{path: "n", kind: ValueNumber},
		{path: "b", kind: ValueBool},
		{path: "z", kind: ValueNull},
		{path: "o", kind: ValueObject},
		{path: "o.k", kind: ValueNumber},
		{path: "a", kind: ValueArray},
		{path: "a[]", kind: ValueBool},
	}
	if !slices.Equal(vals, wantVals) {
		t.Errorf("OnValue observed = %+v, want %+v", vals, wantVals)
	}

	// Cancellation mid-stream.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ext.ExtractBytes(ctx, bytes.Repeat([]byte{'a'}, 1000))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}

func TestRewindBudgetExhaustion(t *testing.T) {
	ext := NewExtractor(Options{
		ReadBufferSize: 64,
		MaxRewindBytes: 64,
	})
	// Stray '[' followed by a valid object larger than 64 bytes, then '\x00' breaking the array.
	largeVal := strings.Repeat("x", 200)
	payload := []byte(`[{"k":"` + largeVal + `"` + `}` + "\x00")
	res, err := ext.ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != DiagRewindBudgetExhausted {
		t.Errorf("expected DiagRewindBudgetExhausted, got %+v", res.Diagnostics)
	}
}
