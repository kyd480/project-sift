package sift

import (
	"bytes"
	"encoding/json"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAdversarialBraceStorm(t *testing.T) {
	const stormSize = 10 * 1024 * 1024
	payload := make([]byte, 0, stormSize+16)
	payload = append(payload, bytes.Repeat([]byte{'{'}, stormSize)...)
	payload = append(payload, []byte(`{"ok":true}`)...)

	res, err := ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(res.Keys, []string{"ok"}) {
		t.Fatalf("Keys = %v, want [ok]", res.Keys)
	}
	if len(res.Documents) != 1 {
		t.Fatalf("len(Documents) = %d, want 1", len(res.Documents))
	}
}

func TestAdversarialBracketStorm(t *testing.T) {
	const stormSize = 10 * 1024 * 1024
	payload := make([]byte, 0, stormSize+16)
	payload = append(payload, bytes.Repeat([]byte{'['}, stormSize)...)
	payload = append(payload, []byte(`{"ok":true}`)...)

	res, err := ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(res.Keys, []string{"ok"}) {
		t.Fatalf("Keys = %v, want [ok]", res.Keys)
	}
	if len(res.Documents) != 1 {
		t.Fatalf("len(Documents) = %d, want 1", len(res.Documents))
	}
}

func TestAdversarialRepeatedStrayBracket(t *testing.T) {
	const repeats = 10_000
	chunk := []byte("[{\"a\":1}\x00")
	payload := bytes.Repeat(chunk, repeats)

	res, err := ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	maxDocs := DefaultOptions().MaxDocuments
	if res.Stats.DocumentsFound != repeats {
		t.Fatalf("DocumentsFound = %d, want %d", res.Stats.DocumentsFound, repeats)
	}
	if len(res.Documents) != maxDocs {
		t.Fatalf("len(Documents) = %d, want %d", len(res.Documents), maxDocs)
	}
	if res.Stats.SuppressedDocuments != repeats-maxDocs {
		t.Fatalf("SuppressedDocuments = %d, want %d", res.Stats.SuppressedDocuments, repeats-maxDocs)
	}
	if !slices.Equal(res.Keys, []string{"a"}) {
		t.Fatalf("Keys = %v, want [a]", res.Keys)
	}
	if res.Stats.RewindsPerformed != repeats {
		t.Errorf("RewindsPerformed = %d, want %d", res.Stats.RewindsPerformed, repeats)
	}
}

func TestMaxDocumentsCapPreservesKeys(t *testing.T) {
	const totalDocs = 200
	var sb strings.Builder
	for i := range totalDocs - 1 {
		if i > 0 {
			sb.WriteByte(0x00)
		}
		sb.WriteString(`{"common":1}`)
	}
	sb.WriteByte(0x00)
	sb.WriteString(`{"common":1,"tail":{"leaf":true}}`)

	res, err := ExtractBytes(t.Context(), []byte(sb.String()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	maxDocs := DefaultOptions().MaxDocuments
	if res.Stats.DocumentsFound != totalDocs {
		t.Fatalf("DocumentsFound = %d, want %d", res.Stats.DocumentsFound, totalDocs)
	}
	if len(res.Documents) != maxDocs {
		t.Fatalf("len(Documents) = %d, want %d", len(res.Documents), maxDocs)
	}
	if res.Stats.SuppressedDocuments != totalDocs-maxDocs {
		t.Fatalf("SuppressedDocuments = %d, want %d", res.Stats.SuppressedDocuments, totalDocs-maxDocs)
	}
	wantPaths := []string{"common", "tail", "tail.leaf"}
	if !slices.Equal(res.Keys, wantPaths) {
		t.Fatalf("Keys = %v, want %v (keys from suppressed docs must still be extracted)", res.Keys, wantPaths)
	}
	wantFlat := []string{"common", "tail", "leaf"}
	if !slices.Equal(res.FlatKeys, wantFlat) {
		t.Fatalf("FlatKeys = %v, want %v", res.FlatKeys, wantFlat)
	}
}

func TestAdversarialDeepNesting(t *testing.T) {
	const depth = 10_000
	var sb strings.Builder
	sb.Grow(depth*6 + 4)
	for range depth {
		sb.WriteString(`{"a":`)
	}
	sb.WriteString("1")
	for range depth {
		sb.WriteByte('}')
	}

	res, err := ExtractBytes(t.Context(), []byte(sb.String()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != DiagDepthLimitExceeded {
		t.Fatalf("expected DiagDepthLimitExceeded, got %+v", res.Diagnostics)
	}
	for _, doc := range res.Documents {
		if !json.Valid([]byte(sb.String())[doc.StartOffset:doc.EndOffset]) {
			t.Fatalf("carved subtree document [%d,%d) is not valid JSON", doc.StartOffset, doc.EndOffset)
		}
	}
}

func TestAdversarialKeyExplosion(t *testing.T) {
	const capKeys = 500
	var sb strings.Builder
	sb.WriteByte('{')
	for i := range capKeys + 50 {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('"')
		sb.WriteByte('k')
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`":1`)
	}
	sb.WriteByte('}')

	ext := NewExtractor(Options{MaxKeysPerDoc: capKeys})
	res, err := ext.ExtractBytes(t.Context(), []byte(sb.String()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Documents) != 0 {
		t.Fatalf("expected 0 docs when key limit exceeded, got %d", len(res.Documents))
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != DiagKeyLimitExceeded {
		t.Fatalf("expected DiagKeyLimitExceeded, got %+v", res.Diagnostics)
	}
}

func TestAdversarialDiagnosticFlood(t *testing.T) {
	const repeats = 5_000
	payload := bytes.Repeat([]byte("{\"a\":\xFF"), repeats)

	res, err := ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	maxDiags := DefaultOptions().MaxDiagnostics
	if len(res.Diagnostics) != maxDiags {
		t.Fatalf("len(Diagnostics) = %d, want %d", len(res.Diagnostics), maxDiags)
	}
	if res.Stats.SuppressedDiagnostics != repeats-maxDiags {
		t.Fatalf("SuppressedDiagnostics = %d, want %d", res.Stats.SuppressedDiagnostics, repeats-maxDiags)
	}
}

type repeatingStream struct {
	chunk     []byte
	remaining int64
	pos       int
}

func (r *repeatingStream) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.remaining > 0 {
		copied := copy(p[n:], r.chunk[r.pos:])
		if int64(copied) > r.remaining {
			copied = int(r.remaining)
		}
		n += copied
		r.remaining -= int64(copied)
		r.pos = (r.pos + copied) % len(r.chunk)
	}
	if r.remaining == 0 {
		return n, io.EOF
	}
	return n, nil
}

func TestLargeStreamingPayload100MiB(t *testing.T) {
	const totalSize = 100 * 1024 * 1024
	// 1 MiB chunk = binary noise + embedded JSON doc.
	chunkSize := 1024 * 1024
	chunk := bytes.Repeat([]byte{0xAA, 0xBB, 0x00, 0x7B, 0x42}, chunkSize/5)
	doc := []byte(`{"batch":"stream","metrics":{"ok":true}}`)
	copy(chunk[len(chunk)-len(doc)-16:], doc)

	var memBefore, memAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memBefore)

	res, err := Extract(t.Context(), &repeatingStream{
		chunk:     chunk,
		remaining: totalSize,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	runtime.GC()
	runtime.ReadMemStats(&memAfter)

	if res.Stats.BytesProcessed != totalSize {
		t.Fatalf("BytesProcessed = %d, want %d", res.Stats.BytesProcessed, totalSize)
	}
	if res.Stats.DocumentsFound != 100 {
		t.Fatalf("DocumentsFound = %d, want 100", res.Stats.DocumentsFound)
	}
	if !slices.Equal(res.Keys, []string{"batch", "metrics", "metrics.ok"}) {
		t.Fatalf("Keys = %v", res.Keys)
	}
	if memAfter.HeapAlloc > memBefore.HeapAlloc+32*1024*1024 {
		t.Errorf("heap grew excessively: before=%d, after=%d", memBefore.HeapAlloc, memAfter.HeapAlloc)
	}
}

func BenchmarkExtractSamplePayloads(b *testing.B) {
	pA, _ := hexBytes("DEADBEEF010000129C41F3077B226F726465724964223A22413142322D3946227D0000FFFFC833")
	pB, _ := hexBytes("CAFEBABE0200003B11E07B22736B75223A22582D313030222C22717479223A352C2277617265686F757365223A7B227A6F6E65223A224334227D7D0D0A00007A7A")
	pC, _ := hexBytes("170303007B424200E17B226E6F7465223A22757365207B20776974682063617265222C22737461747573223A226F6B227D0004D200")
	combined := append(append(pA, pB...), pC...)

	b.SetBytes(int64(len(combined)))
	b.ReportAllocs()
	ext := NewExtractor(DefaultOptions())
	for b.Loop() {
		res, err := ext.ExtractBytes(b.Context(), combined)
		if err != nil || len(res.Documents) != 3 {
			b.Fatalf("unexpected result: docs=%d err=%v", len(res.Documents), err)
		}
	}
}

func BenchmarkExtract10MiBStream(b *testing.B) {
	const size = 10 * 1024 * 1024
	chunk := bytes.Repeat([]byte{0xDE, 0xAD, 0xBE, 0xEF}, 256)
	doc := []byte(`{"id":"12345","nested":{"flag":true},"arr":[{"item":"x"}]}`)
	payload := make([]byte, 0, size)
	for len(payload)+len(chunk)+len(doc) <= size {
		payload = append(payload, chunk...)
		payload = append(payload, doc...)
	}

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	ext := NewExtractor(DefaultOptions())
	for b.Loop() {
		res, err := ext.ExtractBytes(b.Context(), payload)
		if err != nil || len(res.Documents) == 0 {
			b.Fatalf("unexpected result: err=%v", err)
		}
	}
}

func BenchmarkExtractBraceStorm(b *testing.B) {
	const storm = 1024 * 1024
	payload := make([]byte, 0, storm+16)
	payload = append(payload, bytes.Repeat([]byte{'{'}, storm)...)
	payload = append(payload, []byte(`{"ok":true}`)...)

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	ext := NewExtractor(DefaultOptions())
	for b.Loop() {
		res, err := ext.ExtractBytes(b.Context(), payload)
		if err != nil || len(res.Documents) != 1 {
			b.Fatalf("unexpected result: err=%v", err)
		}
	}
}

func hexBytes(s string) ([]byte, error) {
	out := make([]byte, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		v, err := strconv.ParseUint(s[i:i+2], 16, 8)
		if err != nil {
			return nil, err
		}
		out[i/2] = byte(v)
	}
	return out, nil
}

func FuzzExtract(f *testing.F) {
	seeds := [][]byte{
		[]byte("\xde\xad\xbe\xef\x01\x00\x00\x12\x9cA\xf3\x07{\"orderId\":\"A1B2-9F\"}\x00\x00\xff\xff\xc83"),
		[]byte("\xca\xfe\xba\xbe\x02\x00\x00;\x11\xe0{\"sku\":\"X-100\",\"qty\":5,\"warehouse\":{\"zone\":\"C4\"}}\r\n\x00\x00zz"),
		[]byte("\x17\x03\x03\x00{BB\x00\xe1{\"note\":\"use { with care\",\"status\":\"ok\"}\x00\x04\xd2\x00"),
		[]byte(`[{"a":1},{"b":{"c":[true,false,null,-1.23e+4]}}]`),
		[]byte(`{"bad":\x00{"good":1}`),
		[]byte(`{{{[{"x":1}`),
		[]byte(`{"k":"\uD83D\uDE00"}`),
		[]byte(`{"bad":01}{"a":[1,]}`),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	opts := DefaultOptions()
	ext := NewExtractor(opts)

	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := ext.ExtractBytes(t.Context(), data)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Stats.BytesProcessed != int64(len(data)) {
			t.Fatalf("BytesProcessed = %d, want %d", res.Stats.BytesProcessed, len(data))
		}
		if len(res.Diagnostics) > opts.MaxDiagnostics {
			t.Fatalf("len(Diagnostics) = %d > %d", len(res.Diagnostics), opts.MaxDiagnostics)
		}
		for i, doc := range res.Documents {
			if doc.StartOffset < 0 || doc.EndOffset > int64(len(data)) || doc.StartOffset >= doc.EndOffset {
				t.Fatalf("doc %d invalid range [%d, %d) for len %d", i, doc.StartOffset, doc.EndOffset, len(data))
			}
			slice := data[doc.StartOffset:doc.EndOffset]
			if !json.Valid(slice) {
				t.Fatalf("doc %d slice %q is not valid JSON according to encoding/json.Valid", i, slice)
			}
		}
	})
}
