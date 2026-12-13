package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ripsim/project-sift/internal/ingest"
	"github.com/ripsim/project-sift/internal/pipeline"
	"github.com/ripsim/project-sift/internal/store"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	cleaned := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(s)
	b, err := hex.DecodeString(cleaned)
	if err != nil {
		t.Fatalf("decode hex: %v", err)
	}
	return b
}

func newTestServer(t *testing.T, cfg pipeline.Config, srvCfg ServerConfig) (*httptest.Server, *pipeline.Service, store.Store, string) {
	t.Helper()
	ctx := t.Context()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "sift.db")
	spoolDir := filepath.Join(tmp, "spool")

	st, err := store.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg.SpoolDir = spoolDir
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	svc, err := pipeline.NewService(st, cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Shutdown(shutCtx)
	})

	if srvCfg.Logger == nil {
		srvCfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	ts := httptest.NewServer(NewServer(svc, srvCfg))
	t.Cleanup(ts.Close)

	return ts, svc, st, spoolDir
}

func pollBatchCompleted(t *testing.T, baseURL, batchID, keyFormat string) store.Batch {
	t.Helper()
	url := baseURL + "/v1/batches/" + batchID
	if keyFormat != "" {
		url += "?keyFormat=" + keyFormat
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		var b store.Batch
		err = json.NewDecoder(resp.Body).Decode(&b)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("decode batch: %v", err)
		}
		if b.Status != store.BatchStatusBusy {
			return b
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for batch %s completion", batchID)
	return store.Batch{}
}

func TestEndToEndSamplePayloadsAndContentTypes(t *testing.T) {
	ts, _, _, spoolDir := newTestServer(t, pipeline.Config{Workers: 2, QueueSize: 16}, ServerConfig{})

	pA := mustHex(t, "DE AD BE EF 01 00 00 12 9C 41 F3 07 7B 22 6F 72 64 65 72 49 64 22 3A 22 41 31 42 32 2D 39 46 22 7D 00 00 FF FF C8 33")
	pB := mustHex(t, "CA FE BA BE 02 00 00 3B 11 E0 7B 22 73 6B 75 22 3A 22 58 2D 31 30 30 22 2C 22 71 74 79 22 3A 35 2C 22 77 61 72 65 68 6F 75 73 65 22 3A 7B 22 7A 6F 6E 65 22 3A 22 43 34 22 7D 7D 0D 0A 00 00 7A 7A")
	pC := mustHex(t, "17 03 03 00 7B 42 42 00 E1 7B 22 6E 6F 74 65 22 3A 22 75 73 65 20 7B 20 77 69 74 68 20 63 61 72 65 22 2C 22 73 74 61 74 75 73 22 3A 22 6F 6B 22 7D 00 04 D2 00")

	// 1. application/octet-stream (Sample Payload A)
	resp, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeOctetStream, bytes.NewReader(pA))
	if err != nil {
		t.Fatalf("POST octet-stream: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	var upA uploadBatchResponse
	_ = json.NewDecoder(resp.Body).Decode(&upA)
	_ = resp.Body.Close()

	bA := pollBatchCompleted(t, ts.URL, upA.BatchID, "paths")
	if bA.Status != store.BatchStatusCompleted || len(bA.Extracts) != 1 || !slices.Equal(bA.Extracts[0].Keys, []string{"orderId"}) {
		t.Fatalf("unexpected octet-stream batch: %+v", bA)
	}
	if _, statErr := os.Stat(filepath.Join(spoolDir, upA.BatchID)); !os.IsNotExist(statErr) {
		t.Errorf("expected spool dir deleted after completion")
	}

	// 2. multipart/form-data (Payloads A, B, C)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw1, _ := mw.CreateFormFile("files", "a.bin")
	_, _ = fw1.Write(pA)
	fw2, _ := mw.CreateFormFile("files", "b.bin")
	_, _ = fw2.Write(pB)
	fw3, _ := mw.CreateFormFile("files", "c.bin")
	_, _ = fw3.Write(pC)
	_ = mw.Close()

	resp2, err := http.Post(ts.URL+"/v1/batches", mw.FormDataContentType(), &mpBuf)
	if err != nil {
		t.Fatalf("POST multipart: %v", err)
	}
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("multipart status = %d, want 202", resp2.StatusCode)
	}
	var upMP uploadBatchResponse
	_ = json.NewDecoder(resp2.Body).Decode(&upMP)
	_ = resp2.Body.Close()

	bMPPaths := pollBatchCompleted(t, ts.URL, upMP.BatchID, "paths")
	if !slices.Equal(bMPPaths.Extracts[0].Keys, []string{"orderId"}) {
		t.Errorf("multipart A paths = %v", bMPPaths.Extracts[0].Keys)
	}
	if !slices.Equal(bMPPaths.Extracts[1].Keys, []string{"sku", "qty", "warehouse", "warehouse.zone"}) {
		t.Errorf("multipart B paths = %v", bMPPaths.Extracts[1].Keys)
	}
	if !slices.Equal(bMPPaths.Extracts[2].Keys, []string{"note", "status"}) {
		t.Errorf("multipart C paths = %v", bMPPaths.Extracts[2].Keys)
	}

	bMPFlat := pollBatchCompleted(t, ts.URL, upMP.BatchID, "flat")
	if !slices.Equal(bMPFlat.Extracts[1].Keys, []string{"sku", "qty", "warehouse", "zone"}) {
		t.Errorf("multipart B flat = %v", bMPFlat.Extracts[1].Keys)
	}

	// 3. application/vnd.ripsim.framed
	var framed bytes.Buffer
	_ = ingest.WriteFramedPayloads(&framed, pB, pC)
	resp3, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeFramed, &framed)
	if err != nil {
		t.Fatalf("POST framed: %v", err)
	}
	if resp3.StatusCode != http.StatusAccepted {
		t.Fatalf("framed status = %d, want 202", resp3.StatusCode)
	}
	var upF uploadBatchResponse
	_ = json.NewDecoder(resp3.Body).Decode(&upF)
	_ = resp3.Body.Close()

	bF := pollBatchCompleted(t, ts.URL, upF.BatchID, "paths")
	if len(bF.Extracts) != 2 || !slices.Equal(bF.Extracts[1].Keys, []string{"note", "status"}) {
		t.Fatalf("unexpected framed batch: %+v", bF)
	}
}

func TestMalformedDiagnosticsHexContextAndMetrics(t *testing.T) {
	ts, _, _, _ := newTestServer(t, pipeline.Config{Workers: 1, QueueSize: 8}, ServerConfig{})

	malformed := mustHex(t, "DE AD EF BF BD EF BF BD 01 12 EF BF BD 41 EF BF BD 07 7B 22 74 65 73 74 22 3A 20 7B 22 6F 72 64 65 72 49 64 22 3A 22 41 31 42 32 2D 39 46 22 7D EF BF BD EF BF BD EF BF BD 33")
	resp, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeOctetStream, bytes.NewReader(malformed))
	if err != nil {
		t.Fatalf("POST malformed: %v", err)
	}
	var up uploadBatchResponse
	_ = json.NewDecoder(resp.Body).Decode(&up)
	_ = resp.Body.Close()

	b := pollBatchCompleted(t, ts.URL, up.BatchID, "paths")
	// Status remains strictly "completed" even when payloads contain malformed JSON diagnostics.
	if b.Status != store.BatchStatusCompleted {
		t.Fatalf("Status = %q, want completed", b.Status)
	}
	if b.DiagnosticsCount != 1 || b.PayloadsWithDiagnostics != 1 {
		t.Fatalf("DiagnosticsCount=%d PayloadsWithDiagnostics=%d", b.DiagnosticsCount, b.PayloadsWithDiagnostics)
	}
	diag := b.Extracts[0].Diagnostics[0]
	if diag.Code != "malformed_json" || diag.Context == nil || diag.Context.Hex == "" {
		t.Fatalf("expected malformed_json with HexContext, got %+v", diag)
	}

	mResp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer mResp.Body.Close()
	var m pipeline.MetricsSnapshot
	if err := json.NewDecoder(mResp.Body).Decode(&m); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}
	if m.BatchesCompleted != 1 || m.DiagnosticsByCode["malformed_json"] != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestSSESubscriptionLiveAndCompleted(t *testing.T) {
	ts, _, _, _ := newTestServer(t, pipeline.Config{Workers: 1, QueueSize: 16}, ServerConfig{})

	// Large-ish payload so worker is busy or completes while SSE listens.
	payload := append(bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 256*1024), []byte(`{"streamed":true}`)...)
	resp, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeOctetStream, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	var up uploadBatchResponse
	_ = json.NewDecoder(resp.Body).Decode(&up)
	_ = resp.Body.Close()

	// Subscribe to live stream.
	sseResp, err := http.Get(ts.URL + "/v1/batches/" + up.BatchID + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer sseResp.Body.Close()
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}

	var eventNames []string
	scanner := bufio.NewScanner(sseResp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			eventNames = append(eventNames, after)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("SSE scanner err: %v", err)
	}
	if len(eventNames) < 2 || eventNames[0] != "snapshot" || eventNames[len(eventNames)-1] != "batch_completed" {
		t.Fatalf("unexpected SSE events: %v", eventNames)
	}

	// Subscribing again to an already-completed batch emits snapshot + batch_completed and closes immediately.
	sse2, err := http.Get(ts.URL + "/v1/batches/" + up.BatchID + "/events")
	if err != nil {
		t.Fatalf("GET /events completed: %v", err)
	}
	defer sse2.Body.Close()
	bodyBytes, _ := io.ReadAll(sse2.Body)
	if !strings.Contains(string(bodyBytes), "event: snapshot") || !strings.Contains(string(bodyBytes), "event: batch_completed") {
		t.Fatalf("expected snapshot + batch_completed on already-completed batch, got:\n%s", bodyBytes)
	}
}

func TestQueueBackpressureAuthCORSAndOps(t *testing.T) {
	// Test auth, CORS, /openapi.yaml, /healthz, error statuses, and list pagination.
	ts, _, _, _ := newTestServer(t, pipeline.Config{
		Workers:   2,
		QueueSize: 8,
		Limits:    ingest.Limits{MaxPayloadBytes: 32, MaxBatchPayloads: 2},
	}, ServerConfig{
		CORSOrigin: "http://localhost:5173",
		APIKey:     "secret-token-123",
	})

	// /healthz stays open without API key.
	hResp, err := http.Get(ts.URL + "/healthz")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status=%v err=%v", hResp, err)
	}
	_ = hResp.Body.Close()

	// CORS preflight succeeds without auth.
	optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/v1/batches", nil)
	optReq.Header.Set("Origin", "http://localhost:5173")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil || optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS status=%v err=%v", optResp, err)
	}
	if optResp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Errorf("missing CORS header: %+v", optResp.Header)
	}
	_ = optResp.Body.Close()

	// Unauthenticated request returns 401.
	unauthResp, err := http.Get(ts.URL + "/v1/batches")
	if err != nil || unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without API key, got %v err=%v", unauthResp, err)
	}
	_ = unauthResp.Body.Close()

	// Swagger UI (/docs, /swagger) and /openapi.yaml stay open for browser docs even when APIKey is set.
	docsResp, err := http.Get(ts.URL + "/docs")
	if err != nil || docsResp.StatusCode != http.StatusOK {
		t.Fatalf("/docs status=%v err=%v", docsResp, err)
	}
	docsBody, _ := io.ReadAll(docsResp.Body)
	_ = docsResp.Body.Close()
	if ct := docsResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("/docs Content-Type = %q", ct)
	}
	if !strings.Contains(string(docsBody), "SwaggerUIBundle") || !strings.Contains(string(docsBody), "/openapi.yaml") {
		t.Fatalf("unexpected /docs HTML")
	}

	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	swResp, err := noRedirectClient.Get(ts.URL + "/swagger")
	if err != nil || swResp.StatusCode != http.StatusFound || swResp.Header.Get("Location") != "/docs" {
		t.Fatalf("/swagger redirect mismatch: resp=%v err=%v", swResp, err)
	}
	_ = swResp.Body.Close()

	// /openapi.yaml works both open and with Bearer auth.
	oaReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/openapi.yaml", nil)
	oaReq.Header.Set("Authorization", "Bearer secret-token-123")
	oaResp, err := http.DefaultClient.Do(oaReq)
	if err != nil || oaResp.StatusCode != http.StatusOK {
		t.Fatalf("/openapi.yaml status=%v err=%v", oaResp, err)
	}
	oaBody, _ := io.ReadAll(oaResp.Body)
	_ = oaResp.Body.Close()
	if !strings.Contains(string(oaBody), "openapi: 3.1.0") {
		t.Fatalf("unexpected openapi spec")
	}

	// Unsupported Media Type -> 415.
	uReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/batches", strings.NewReader(`{}`))
	uReq.Header.Set("X-API-Key", "secret-token-123")
	uReq.Header.Set("Content-Type", "application/json")
	uResp, _ := http.DefaultClient.Do(uReq)
	if uResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", uResp.StatusCode)
	}
	_ = uResp.Body.Close()

	// Oversize payload -> 413.
	bigReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/batches", bytes.NewReader(bytes.Repeat([]byte{'x'}, 40)))
	bigReq.Header.Set("X-API-Key", "secret-token-123")
	bigReq.Header.Set("Content-Type", ingest.MediaTypeOctetStream)
	bigResp, _ := http.DefaultClient.Do(bigReq)
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", bigResp.StatusCode)
	}
	_ = bigResp.Body.Close()

	// Missing batch -> 404.
	nfReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/batches/b_missing", nil)
	nfReq.Header.Set("X-API-Key", "secret-token-123")
	nfResp, _ := http.DefaultClient.Do(nfReq)
	if nfResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", nfResp.StatusCode)
	}
	_ = nfResp.Body.Close()
}

func TestQueueFullReturns503(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	st, err := store.OpenSQLite(ctx, filepath.Join(tmp, "sift.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()

	svc, err := pipeline.NewService(st, pipeline.Config{
		SpoolDir:  filepath.Join(tmp, "spool"),
		Workers:   1,
		QueueSize: 1,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	// Do not start workers yet? Actually Service requires started=true, so upload several fast bursts on 1 worker + QueueSize=1 with large payload.
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Shutdown(shutCtx)
	}()

	ts := httptest.NewServer(NewServer(svc, ServerConfig{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}))
	defer ts.Close()

	// 16 MiB binary noise keeps worker busy long enough for queue size 1 to saturate.
	big := append(bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 4*1024*1024), []byte(`{"k":1}`)...)
	saw503 := false
	for range 10 {
		resp, err := http.Post(ts.URL+"/v1/batches", ingest.MediaTypeOctetStream, bytes.NewReader(big))
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			if resp.Header.Get("Retry-After") == "" {
				t.Errorf("expected Retry-After header on 503")
			}
			saw503 = true
			break
		}
	}
	if !saw503 {
		t.Fatalf("expected at least one 503 Service Unavailable under queue saturation")
	}
}

func TestRestartRecovery(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "sift.db")
	spoolDir := filepath.Join(tmp, "spool")
	if err := os.MkdirAll(filepath.Join(spoolDir, "b_intact"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	intactSpool := filepath.Join(spoolDir, "b_intact", "0.bin")
	if err := os.WriteFile(intactSpool, []byte(`{"recovered":true}`), 0o600); err != nil {
		t.Fatalf("write spool: %v", err)
	}

	st, err := store.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	// Batch 1: intact spool file -> should be re-queued and completed on Start.
	if err := st.CreateBatch(ctx, &store.Batch{
		BatchID:   "b_intact",
		Status:    store.BatchStatusBusy,
		Progress:  store.BatchProgress{TotalPayloads: 1, TotalBytes: 18},
		CreatedAt: now,
		UpdatedAt: now,
		Extracts: []store.PayloadExtract{
			{PayloadIndex: 0, Status: store.PayloadStatusQueued, SizeBytes: 18, SpoolPath: intactSpool},
		},
	}); err != nil {
		t.Fatalf("CreateBatch intact: %v", err)
	}

	// Batch 2: missing spool file -> should be marked failed on Start.
	if err := st.CreateBatch(ctx, &store.Batch{
		BatchID:   "b_lost",
		Status:    store.BatchStatusBusy,
		Progress:  store.BatchProgress{TotalPayloads: 1, TotalBytes: 10},
		CreatedAt: now,
		UpdatedAt: now,
		Extracts: []store.PayloadExtract{
			{PayloadIndex: 0, Status: store.PayloadStatusQueued, SizeBytes: 10, SpoolPath: filepath.Join(spoolDir, "b_lost", "0.bin")},
		},
	}); err != nil {
		t.Fatalf("CreateBatch lost: %v", err)
	}

	svc, err := pipeline.NewService(st, pipeline.Config{
		SpoolDir:  spoolDir,
		Workers:   1,
		QueueSize: 8,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Shutdown(shutCtx)
	}()

	ts := httptest.NewServer(NewServer(svc, ServerConfig{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}))
	defer ts.Close()

	b1 := pollBatchCompleted(t, ts.URL, "b_intact", "paths")
	if b1.Status != store.BatchStatusCompleted || !slices.Equal(b1.Extracts[0].Keys, []string{"recovered"}) {
		t.Fatalf("recovered batch mismatch: %+v", b1)
	}
	b2 := pollBatchCompleted(t, ts.URL, "b_lost", "paths")
	if b2.Status != store.BatchStatusFailed || !strings.Contains(b2.ErrorMessage, "restart") {
		t.Fatalf("lost batch mismatch: %+v", b2)
	}
}

func TestStaticSPAServingAndFallback(t *testing.T) {
	staticRoot := t.TempDir()
	assetsDir := filepath.Join(staticRoot, "assets")
	if err := os.MkdirAll(assetsDir, 0o750); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	indexHTML := "<!doctype html><html><body>Project Sift SPA</body></html>"
	assetJS := "console.log('sift');"
	if err := os.WriteFile(filepath.Join(staticRoot, "index.html"), []byte(indexHTML), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "app.js"), []byte(assetJS), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	ts, _, _, _ := newTestServer(t, pipeline.Config{Workers: 1, QueueSize: 8}, ServerConfig{
		StaticDir: staticRoot,
		APIKey:    "spa-secret",
	})

	// 1. Root serves index.html with no-cache, even when APIKey is configured.
	rootResp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rootBody, _ := io.ReadAll(rootResp.Body)
	_ = rootResp.Body.Close()
	if rootResp.StatusCode != http.StatusOK || string(rootBody) != indexHTML {
		t.Fatalf("GET / status=%d body=%q", rootResp.StatusCode, rootBody)
	}
	if cc := rootResp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("GET / Cache-Control = %q, want no-cache", cc)
	}

	// 2. Hashed asset serves with immutable cache header.
	jsResp, err := http.Get(ts.URL + "/assets/app.js")
	if err != nil {
		t.Fatalf("GET /assets/app.js: %v", err)
	}
	jsBody, _ := io.ReadAll(jsResp.Body)
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK || string(jsBody) != assetJS {
		t.Fatalf("GET /assets/app.js status=%d body=%q", jsResp.StatusCode, jsBody)
	}
	if cc := jsResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("GET /assets/app.js Cache-Control = %q", cc)
	}

	// 3. Unknown client route falls back to index.html.
	spaResp, err := http.Get(ts.URL + "/batches/b_123")
	if err != nil {
		t.Fatalf("GET /batches/b_123: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || string(spaBody) != indexHTML {
		t.Fatalf("SPA fallback status=%d body=%q", spaResp.StatusCode, spaBody)
	}

	// 4. Missing asset returns 404 (not index.html).
	missAssetResp, err := http.Get(ts.URL + "/assets/missing.js")
	if err != nil {
		t.Fatalf("GET /assets/missing.js: %v", err)
	}
	_ = missAssetResp.Body.Close()
	if missAssetResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", missAssetResp.StatusCode)
	}

	// 5. Unknown /v1/* path still requires auth or returns JSON 404 (not index.html).
	unauthAPI, err := http.Get(ts.URL + "/v1/batches")
	if err != nil {
		t.Fatalf("GET /v1/batches: %v", err)
	}
	_ = unauthAPI.Body.Close()
	if unauthAPI.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/batches without key status = %d, want 401", unauthAPI.StatusCode)
	}

	unkReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/unknown", nil)
	unkReq.Header.Set("X-API-Key", "spa-secret")
	unkResp, err := http.DefaultClient.Do(unkReq)
	if err != nil {
		t.Fatalf("GET /v1/unknown: %v", err)
	}
	var env errorEnvelope
	_ = json.NewDecoder(unkResp.Body).Decode(&env)
	_ = unkResp.Body.Close()
	if unkResp.StatusCode != http.StatusNotFound || env.Error.Code != "not_found" {
		t.Fatalf("GET /v1/unknown status=%d env=%+v", unkResp.StatusCode, env)
	}

	// 6. /healthz and /docs continue working cleanly.
	for _, p := range []string{"/healthz", "/docs"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", p, resp.StatusCode)
		}
	}
}

func TestUploadRateLimiting(t *testing.T) {
	ts, _, _, _ := newTestServer(t, pipeline.Config{Workers: 2, QueueSize: 16}, ServerConfig{
		RateLimitRPM: 2,
	})

	postForIP := func(ip string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/batches", strings.NewReader(`{"ok":true}`))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", ingest.MediaTypeOctetStream)
		req.Header.Set("X-Forwarded-For", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do POST: %v", err)
		}
		return resp
	}

	// First 2 uploads from 203.0.113.10 succeed.
	for i := range 2 {
		r := postForIP("203.0.113.10")
		_ = r.Body.Close()
		if r.StatusCode != http.StatusAccepted {
			t.Fatalf("upload %d status = %d, want 202", i+1, r.StatusCode)
		}
	}

	// 3rd upload from same IP triggers 429 with Retry-After and rate_limited code.
	r3 := postForIP("203.0.113.10")
	var env errorEnvelope
	_ = json.NewDecoder(r3.Body).Decode(&env)
	_ = r3.Body.Close()
	if r3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("3rd upload status = %d, want 429", r3.StatusCode)
	}
	if r3.Header.Get("Retry-After") == "" {
		t.Errorf("expected Retry-After header on 429 response")
	}
	if env.Error.Code != "rate_limited" {
		t.Errorf("error.code = %q, want rate_limited", env.Error.Code)
	}

	// Separate client IP still succeeds.
	other := postForIP("203.0.113.11")
	_ = other.Body.Close()
	if other.StatusCode != http.StatusAccepted {
		t.Fatalf("other IP status = %d, want 202", other.StatusCode)
	}

	// GET requests from rate-limited IP are unaffected.
	getReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/batches", nil)
	getReq.Header.Set("X-Forwarded-For", "203.0.113.10")
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatalf("GET /v1/batches: %v", err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/batches status = %d, want 200", getResp.StatusCode)
	}
}
