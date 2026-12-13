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
	if res.Stats.FalseStartsSkipped != stormSize {
		t.Fatalf("FalseStartsSkipped = %d, want %d", res.Stats.FalseStartsSkipped, stormSize)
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
}

func TestAdversarialRepeatedStrayBracket(t *testing.T) {
	const repeats = 10_000
	chunk := []byte("[{\"a\":1}\x00")
	payload := bytes.Repeat(chunk, repeats)

	res, err := ExtractBytes(t.Context(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(res.Keys, []string{"a"}) {
		t.Fatalf("Keys = %v, want [a]", res.Keys)
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("Diagnostics = %+v, want empty", res.Diagnostics)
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

	raw := []byte(sb.String())
	ext := NewExtractor(DefaultOptions())
	var committed int
	res, err := ext.extract(t.Context(), bytes.NewReader(raw), func(startOffset, endOffset int64) {
		committed++
		if !json.Valid(raw[startOffset:endOffset]) {
			t.Fatalf("carved subtree object [%d,%d) is not valid JSON", startOffset, endOffset)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != DiagDepthLimitExceeded {
		t.Fatalf("expected DiagDepthLimitExceeded, got %+v", res.Diagnostics)
	}
	if committed != 1 {
		t.Fatalf("expected 1 innermost valid subtree object, got %d", committed)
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
	if len(res.Keys) != 0 {
		t.Fatalf("expected 0 keys when key limit exceeded, got %v", res.Keys)
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != DiagKeyLimitExceeded {
		t.Fatalf("expected DiagKeyLimitExceeded, got %+v", res.Diagnostics)
	}
}

func TestAdversarialGlobalKeyExplosion(t *testing.T) {
	const capKeys = 500
	var sb strings.Builder
	for i := range capKeys + 100 {
		sb.WriteString(`{"k`)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`":1}`)
	}

	ext := NewExtractor(Options{MaxTotalKeys: capKeys})
	res, err := ext.ExtractBytes(t.Context(), []byte(sb.String()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Keys) != capKeys {
		t.Fatalf("len(Keys) = %d, want %d", len(res.Keys), capKeys)
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != DiagKeyLimitExceeded {
		t.Fatalf("expected 1 DiagKeyLimitExceeded, got %+v", res.Diagnostics)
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
	// 1 MiB chunk = binary noise + embedded JSON object.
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
	if !slices.Equal(res.Keys, []string{"batch", "metrics", "ok"}) {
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
		if err != nil || len(res.Keys) != 7 {
			b.Fatalf("unexpected result: keys=%d err=%v", len(res.Keys), err)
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
		if err != nil || len(res.Keys) == 0 {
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
		if err != nil || len(res.Keys) != 1 {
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
		res, err := ext.extract(t.Context(), bytes.NewReader(data), func(startOffset, endOffset int64) {
			if startOffset < 0 || endOffset > int64(len(data)) || startOffset >= endOffset {
				t.Fatalf("invalid carved object range [%d, %d) for len %d", startOffset, endOffset, len(data))
			}
			slice := data[startOffset:endOffset]
			if !json.Valid(slice) {
				t.Fatalf("slice %q is not valid JSON according to encoding/json.Valid", slice)
			}
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Stats.BytesProcessed != int64(len(data)) {
			t.Fatalf("BytesProcessed = %d, want %d", res.Stats.BytesProcessed, len(data))
		}
		if len(res.Diagnostics) > opts.MaxDiagnostics {
			t.Fatalf("len(Diagnostics) = %d > %d", len(res.Diagnostics), opts.MaxDiagnostics)
		}
	})
}
