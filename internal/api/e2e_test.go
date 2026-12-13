package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kyd480/project-sift/internal/ingest"
	"github.com/kyd480/project-sift/internal/pipeline"
	"github.com/kyd480/project-sift/internal/store"
)

func TestE2EAllCommittedSampleFixtures(t *testing.T) {
	ts, _, _, spoolDir := newTestServer(t, pipeline.Config{
		Workers:   4,
		QueueSize: 16,
	}, ServerConfig{})

	type expectedSample struct {
		file         string
		wantKeys     []string
		wantDiagCode string
		wantDiagOff  int64
		wantMinFalse int
	}

	fixtures := []expectedSample{
		{
			file:     "payload-a.bin",
			wantKeys: []string{"orderId"},
		},
		{
			file:     "payload-b.bin",
			wantKeys: []string{"sku", "qty", "warehouse", "zone"},
		},
		{
			file:         "payload-c.bin",
			wantKeys:     []string{"note", "status"},
			wantMinFalse: 1,
		},
		{
			file:         "edge-01-partial-outer.bin",
			wantKeys:     []string{},
			wantDiagCode: "malformed_json",
			wantDiagOff:  48,
		},
		{
			file:         "edge-01b-truncated-eof.bin",
			wantKeys:     []string{},
			wantDiagCode: "truncated_json",
			wantDiagOff:  23,
		},
		{
			file:         "edge-02-mixed-valid-malformed-valid.bin",
			wantKeys:     []string{"first", "second", "nested", "ok"},
			wantDiagCode: "malformed_json",
			wantDiagOff:  37,
		},
		{
			file:         "edge-03-false-starts-and-string-braces.bin",
			wantKeys:     []string{"note", "status"},
			wantMinFalse: 5,
		},
		{
			file:     "edge-04-nested-flat-dedup-and-special-keys.bin",
			wantKeys: []string{"warehouse", "zone", "shipping", "a.b", "items", "id", "meta.v1", "tag", "", `quote"key`},
		},
		{
			file:     "edge-05-root-arrays-and-stray-bracket.bin",
			wantKeys: []string{"strayId", "arrId", "kind"},
		},
		{
			file:         "edge-06-invalid-utf8.bin",
			wantKeys:     []string{"recovered", "next", "v"},
			wantDiagCode: "invalid_utf8",
			wantDiagOff:  11,
		},
		{
			file:         "edge-07-noise-only-no-json.bin",
			wantKeys:     []string{},
			wantDiagCode: "no_json_found",
			wantDiagOff:  23,
			wantMinFalse: 3,
		},
		{
			file:         "edge-08-deep-nesting.bin",
			wantKeys:     []string{"d"},
			wantDiagCode: "depth_limit_exceeded",
			wantDiagOff:  322,
		},
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	var totalBytes int64
	for _, tc := range fixtures {
		data, err := os.ReadFile(filepath.Join("..", "..", "samples", tc.file))
		if err != nil {
			t.Fatalf("read fixture %s: %v", tc.file, err)
		}
		totalBytes += int64(len(data))
		fw, err := mw.CreateFormFile("files", tc.file)
		if err != nil {
			t.Fatalf("CreateFormFile %s: %v", tc.file, err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatalf("Write fixture %s: %v", tc.file, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	resp, err := http.Post(ts.URL+"/v1/batches", mw.FormDataContentType(), &mpBuf)
	if err != nil {
		t.Fatalf("POST multipart samples: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST status = %d, want 202", resp.StatusCode)
	}
	var up uploadBatchResponse
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	_ = resp.Body.Close()

	if up.PayloadCount != len(fixtures) || up.TotalBytes != totalBytes {
		t.Fatalf("upload response mismatch: %+v (want %d payloads, %d B)", up, len(fixtures), totalBytes)
	}

	b := pollBatchCompleted(t, ts.URL, up.BatchID)
	if b.Status != store.BatchStatusCompleted {
		t.Fatalf("batch status = %q, want completed (err=%q)", b.Status, b.ErrorMessage)
	}
	if len(b.Extracts) != len(fixtures) {
		t.Fatalf("len(Extracts) = %d, want %d", len(b.Extracts), len(fixtures))
	}

	wantTotalDiags := 0
	wantPayloadsWithDiags := 0
	for i, tc := range fixtures {
		ex := b.Extracts[i]
		if ex.Filename != tc.file {
			t.Errorf("[%d] filename = %q, want %q", i, ex.Filename, tc.file)
		}
		if !slices.Equal(ex.Keys, tc.wantKeys) {
			t.Errorf("%s keys = %#v, want %#v", tc.file, ex.Keys, tc.wantKeys)
		}
		if ex.Stats.FalseStartsSkipped < tc.wantMinFalse {
			t.Errorf("%s FalseStartsSkipped = %d, want >= %d", tc.file, ex.Stats.FalseStartsSkipped, tc.wantMinFalse)
		}
		if tc.wantDiagCode == "" {
			if len(ex.Diagnostics) != 0 {
				t.Errorf("%s unexpected diagnostics: %+v", tc.file, ex.Diagnostics)
			}
			continue
		}
		wantTotalDiags++
		wantPayloadsWithDiags++
		if len(ex.Diagnostics) != 1 {
			t.Fatalf("%s len(Diagnostics) = %d, want 1 (%+v)", tc.file, len(ex.Diagnostics), ex.Diagnostics)
		}
		d := ex.Diagnostics[0]
		if string(d.Code) != tc.wantDiagCode || d.Offset != tc.wantDiagOff {
			t.Errorf("%s diag = %s@%d, want %s@%d", tc.file, d.Code, d.Offset, tc.wantDiagCode, tc.wantDiagOff)
		}
		if d.Context == nil || d.Context.Hex == "" {
			t.Errorf("%s expected non-empty HexContext", tc.file)
		}
	}

	if b.DiagnosticsCount != wantTotalDiags || b.PayloadsWithDiagnostics != wantPayloadsWithDiags {
		t.Errorf("batch diags=%d payloadDiags=%d, want %d/%d",
			b.DiagnosticsCount, b.PayloadsWithDiagnostics, wantTotalDiags, wantPayloadsWithDiags)
	}

	// Spool directory for completed batch must be removed cleanly.
	if _, err := os.Stat(filepath.Join(spoolDir, up.BatchID)); !os.IsNotExist(err) {
		t.Errorf("expected spool dir deleted after completion, got err=%v", err)
	}

	// Normalized SQLite ListBatches rollups must match GetBatch exactly.
	listResp, err := http.Get(ts.URL + "/v1/batches")
	if err != nil {
		t.Fatalf("GET /v1/batches: %v", err)
	}
	var listed struct {
		Batches []store.Batch `json:"batches"`
		Total   int           `json:"total"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode /v1/batches: %v", err)
	}
	_ = listResp.Body.Close()
	if listed.Total != 1 || len(listed.Batches) != 1 {
		t.Fatalf("unexpected /v1/batches: %+v", listed)
	}
	summary := listed.Batches[0]
	if summary.Progress != b.Progress || summary.DiagnosticsCount != b.DiagnosticsCount || summary.PayloadsWithDiagnostics != b.PayloadsWithDiagnostics {
		t.Fatalf("ListBatches summary %+v disagrees with GetBatch %+v", summary, b.Progress)
	}

	// Metrics must accurately match the processed batch.
	mResp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer mResp.Body.Close()
	var m pipeline.MetricsSnapshot
	if err := json.NewDecoder(mResp.Body).Decode(&m); err != nil {
		t.Fatalf("decode /metrics: %v", err)
	}
	if m.BatchesCompleted != 1 || m.PayloadsProcessed != int64(len(fixtures)) || m.BytesProcessed != totalBytes {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	if m.DiagnosticsTotal != int64(wantTotalDiags) || m.DiagnosticsByCode["malformed_json"] != 2 || m.DiagnosticsByCode["invalid_utf8"] != 1 {
		t.Fatalf("unexpected diagnostics metrics: total=%d byCode=%+v", m.DiagnosticsTotal, m.DiagnosticsByCode)
	}
}

func TestE2EConcurrentMixedBatchesAndLargeStream(t *testing.T) {
	ts, _, _, spoolDir := newTestServer(t, pipeline.Config{
		Workers:   4,
		QueueSize: 32,
	}, ServerConfig{})

	// Construct a 32 MiB stream containing noise, valid JSON, and a midstream invalid_utf8 fragment.
	const halfSize = 16 * 1024 * 1024
	noiseBlock := bytes.Repeat([]byte{0xDE, 0xAD, 0x7B, 0x42}, 1024) // 4 KiB
	largeBuf := make([]byte, 0, halfSize*2+1024)
	for len(largeBuf) < halfSize {
		largeBuf = append(largeBuf, noiseBlock...)
	}
	largeBuf = append(largeBuf, []byte(`{"head":{"seq":1}}`)...)
	largeBuf = append(largeBuf, []byte("{\"corrupt\":\"\xFF")...)
	for len(largeBuf) < halfSize*2 {
		largeBuf = append(largeBuf, noiseBlock...)
	}
	largeBuf = append(largeBuf, []byte(`{"tail":{"done":true}}`)...)

	// Upload the 32 MiB payload first and subscribe immediately via SSE.
	largeResp, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeOctetStream, bytes.NewReader(largeBuf))
	if err != nil {
		t.Fatalf("POST large batch: %v", err)
	}
	if largeResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST large status = %d, want 202", largeResp.StatusCode)
	}
	var upLarge uploadBatchResponse
	_ = json.NewDecoder(largeResp.Body).Decode(&upLarge)
	_ = largeResp.Body.Close()

	// Concurrently upload 5 additional batches using all 3 supported Content-Types.
	var wg sync.WaitGroup
	batchIDs := make([]string, 6)
	batchIDs[0] = upLarge.BatchID
	var errMu sync.Mutex
	var postErr error

	for idx := 1; idx <= 5; idx++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var ct string
			var body bytes.Buffer
			switch i % 3 {
			case 0:
				ct = ingest.MediaTypeOctetStream
				body.WriteString(`{"worker":true,"octet":1}`)
			case 1:
				var framed bytes.Buffer
				_ = ingest.WriteFramedPayloads(&framed, []byte(`{"framed":1}`), []byte(`{"second":2}`))
				ct = ingest.MediaTypeFramed
				body = framed
			case 2:
				mw := multipart.NewWriter(&body)
				fw, _ := mw.CreateFormFile("files", "part.bin")
				_, _ = fw.Write([]byte(`{"multi":"ok"}`))
				_ = mw.Close()
				ct = mw.FormDataContentType()
			}
			r, err := http.Post(ts.URL+"/v1/batches", ct, &body)
			if err != nil {
				errMu.Lock()
				postErr = err
				errMu.Unlock()
				return
			}
			defer r.Body.Close()
			if r.StatusCode != http.StatusAccepted {
				errMu.Lock()
				postErr = context.DeadlineExceeded
				errMu.Unlock()
				return
			}
			var up uploadBatchResponse
			_ = json.NewDecoder(r.Body).Decode(&up)
			batchIDs[i] = up.BatchID
		}(idx)
	}

	// Stream the 32 MiB batch over SSE until terminal completion.
	sseResp, err := http.Get(ts.URL + "/v1/batches/" + upLarge.BatchID + "/events")
	if err != nil {
		t.Fatalf("GET /events large: %v", err)
	}
	defer sseResp.Body.Close()

	var sseEvents []string
	sc := bufio.NewScanner(sseResp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			sseEvents = append(sseEvents, after)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("SSE scan: %v", err)
	}
	wg.Wait()
	if postErr != nil {
		t.Fatalf("concurrent batch upload error: %v", postErr)
	}

	if len(sseEvents) < 2 || sseEvents[0] != "snapshot" || sseEvents[len(sseEvents)-1] != "batch_completed" {
		t.Fatalf("unexpected SSE lifecycle for 32MiB stream: %v", sseEvents)
	}

	largeBatch := pollBatchCompleted(t, ts.URL, upLarge.BatchID)
	if !slices.Equal(largeBatch.Extracts[0].Keys, []string{"head", "seq", "tail", "done"}) {
		t.Fatalf("large batch keys = %v", largeBatch.Extracts[0].Keys)
	}
	if len(largeBatch.Extracts[0].Diagnostics) != 1 || largeBatch.Extracts[0].Diagnostics[0].Code != "invalid_utf8" {
		t.Fatalf("large batch diagnostics = %+v", largeBatch.Extracts[0].Diagnostics)
	}

	// Wait for all remaining concurrent batches to complete cleanly.
	for _, id := range batchIDs[1:] {
		b := pollBatchCompleted(t, ts.URL, id)
		if b.Status != store.BatchStatusCompleted {
			t.Fatalf("batch %s status = %q", id, b.Status)
		}
	}

	// Confirm zero leftover directories inside spoolDir.
	entries, err := os.ReadDir(spoolDir)
	if err != nil {
		t.Fatalf("ReadDir spool: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected empty spoolDir after completion, found %d entries", len(entries))
	}

	// Verify pagination across all 6 completed batches.
	p1Resp, err := http.Get(ts.URL + "/v1/batches?limit=3&offset=0&status=completed")
	if err != nil {
		t.Fatalf("GET page 1: %v", err)
	}
	var page1 struct {
		Batches []store.Batch `json:"batches"`
		Total   int           `json:"total"`
	}
	_ = json.NewDecoder(p1Resp.Body).Decode(&page1)
	_ = p1Resp.Body.Close()

	p2Resp, err := http.Get(ts.URL + "/v1/batches?limit=3&offset=3&status=completed")
	if err != nil {
		t.Fatalf("GET page 2: %v", err)
	}
	var page2 struct {
		Batches []store.Batch `json:"batches"`
		Total   int           `json:"total"`
	}
	_ = json.NewDecoder(p2Resp.Body).Decode(&page2)
	_ = p2Resp.Body.Close()

	if page1.Total != 6 || len(page1.Batches) != 3 || page2.Total != 6 || len(page2.Batches) != 3 {
		t.Fatalf("pagination mismatch: page1=(total=%d len=%d) page2=(total=%d len=%d)",
			page1.Total, len(page1.Batches), page2.Total, len(page2.Batches))
	}
}

func TestE2EBuiltSPAServingAndCoexistence(t *testing.T) {
	distDir := filepath.Join("..", "..", "web", "dist")
	indexBytes, err := os.ReadFile(filepath.Join(distDir, "index.html"))
	if err != nil {
		t.Skipf("skipping built SPA integration test (run `npm run build` inside web/ first): %v", err)
	}

	ts, _, _, _ := newTestServer(t, pipeline.Config{Workers: 2, QueueSize: 8}, ServerConfig{
		StaticDir: distDir,
	})

	// 1. Root serves built index.html with no-cache.
	rootResp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rootBody, _ := io.ReadAll(rootResp.Body)
	_ = rootResp.Body.Close()
	if rootResp.StatusCode != http.StatusOK || !bytes.Equal(rootBody, indexBytes) {
		t.Fatalf("GET / mismatch: status=%d len=%d", rootResp.StatusCode, len(rootBody))
	}
	if cc := rootResp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("GET / Cache-Control = %q, want no-cache", cc)
	}

	// 2. Referenced /assets/* JS & CSS bundles serve 200 with immutable cache headers.
	assetRe := regexp.MustCompile(`/(assets/[^"'\s>]+)`)
	matches := assetRe.FindAllStringSubmatch(string(indexBytes), -1)
	if len(matches) == 0 {
		t.Fatalf("expected hashed /assets/* references in web/dist/index.html")
	}
	for _, m := range matches {
		assetURL := ts.URL + "/" + m[1]
		aResp, err := http.Get(assetURL)
		if err != nil {
			t.Fatalf("GET %s: %v", assetURL, err)
		}
		_ = aResp.Body.Close()
		if aResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", assetURL, aResp.StatusCode)
		}
		if cc := aResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("GET %s Cache-Control = %q, want immutable", assetURL, cc)
		}
	}

	// 3. Unknown client-side SPA routes fall back to index.html, while API/ops routes remain isolated.
	spaResp, err := http.Get(ts.URL + "/batches/b_nonexistent")
	if err != nil {
		t.Fatalf("GET SPA route: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !bytes.Equal(spaBody, indexBytes) {
		t.Fatalf("SPA fallback mismatch: status=%d", spaResp.StatusCode)
	}

	for _, ep := range []string{"/healthz", "/metrics", "/docs", "/openapi.yaml", "/v1/batches"} {
		r, err := http.Get(ts.URL + ep)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", ep, r.StatusCode)
		}
	}
}

func TestE2EPersistenceAcrossReopen(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "sift.db")
	spoolDir := filepath.Join(tmp, "spool")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	var batchID string
	var original store.Batch

	// Phase A: boot server, upload a multi-payload batch, wait for completion, then shut down cleanly.
	{
		ctx := t.Context()
		st, err := store.OpenSQLite(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenSQLite phase A: %v", err)
		}
		svc, err := pipeline.NewService(st, pipeline.Config{
			SpoolDir:  spoolDir,
			Workers:   2,
			QueueSize: 8,
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("NewService phase A: %v", err)
		}
		if err := svc.Start(ctx); err != nil {
			t.Fatalf("Start phase A: %v", err)
		}
		ts := httptest.NewServer(NewServer(svc, ServerConfig{Logger: logger}))

		var mpBuf bytes.Buffer
		mw := multipart.NewWriter(&mpBuf)
		fw1, _ := mw.CreateFormFile("files", "ok.bin")
		_, _ = fw1.Write([]byte(`{"sku":"R-9","warehouse":{"zone":"W2"}}`))
		fw2, _ := mw.CreateFormFile("files", "bad.bin")
		_, _ = fw2.Write([]byte(`{"broken":`))
		_ = mw.Close()

		resp, err := http.Post(ts.URL+"/v1/batches", mw.FormDataContentType(), &mpBuf)
		if err != nil {
			t.Fatalf("POST phase A: %v", err)
		}
		var up uploadBatchResponse
		_ = json.NewDecoder(resp.Body).Decode(&up)
		_ = resp.Body.Close()
		batchID = up.BatchID

		original = pollBatchCompleted(t, ts.URL, batchID)

		ts.Close()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = svc.Shutdown(shutCtx)
		cancel()
		_ = st.Close()
	}

	// Phase B: reopen SQLite & service from the same DB path and verify identical state via HTTP.
	{
		ctx := t.Context()
		st, err := store.OpenSQLite(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenSQLite phase B: %v", err)
		}
		defer st.Close()
		svc, err := pipeline.NewService(st, pipeline.Config{
			SpoolDir:  spoolDir,
			Workers:   2,
			QueueSize: 8,
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("NewService phase B: %v", err)
		}
		if err := svc.Start(ctx); err != nil {
			t.Fatalf("Start phase B: %v", err)
		}
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = svc.Shutdown(shutCtx)
		}()

		ts := httptest.NewServer(NewServer(svc, ServerConfig{Logger: logger}))
		defer ts.Close()

		resp, err := http.Get(ts.URL + "/v1/batches/" + batchID)
		if err != nil {
			t.Fatalf("GET after reopen: %v", err)
		}
		var reopened store.Batch
		if err := json.NewDecoder(resp.Body).Decode(&reopened); err != nil {
			t.Fatalf("decode after reopen: %v", err)
		}
		_ = resp.Body.Close()

		if reopened.Status != store.BatchStatusCompleted || reopened.Progress != original.Progress {
			t.Fatalf("reopened batch mismatch: got %+v, want %+v", reopened.Progress, original.Progress)
		}
		if reopened.DiagnosticsCount != 1 || reopened.PayloadsWithDiagnostics != 1 {
			t.Fatalf("reopened diagnostics mismatch: %d/%d", reopened.DiagnosticsCount, reopened.PayloadsWithDiagnostics)
		}
		if !slices.Equal(reopened.Extracts[0].Keys, []string{"sku", "warehouse", "zone"}) {
			t.Fatalf("reopened payload 0 keys = %v", reopened.Extracts[0].Keys)
		}
		if len(reopened.Extracts[1].Diagnostics) != 1 || reopened.Extracts[1].Diagnostics[0].Context == nil {
			t.Fatalf("reopened payload 1 diagnostics = %+v", reopened.Extracts[1].Diagnostics)
		}
	}
}
