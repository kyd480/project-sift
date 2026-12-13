// Command siftd runs the Project Sift HTTP API server and asynchronous extraction pipeline.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kyd480/project-sift/internal/api"
	"github.com/kyd480/project-sift/internal/ingest"
	"github.com/kyd480/project-sift/internal/pipeline"
	"github.com/kyd480/project-sift/internal/store"
)

func main() {
	var (
		addr             = flag.String("addr", defaultListenAddr(), "HTTP listen address")
		dbPath           = flag.String("db", envString("SIFT_DB", "data/sift.db"), "SQLite database path")
		spoolDir         = flag.String("spool", envString("SIFT_SPOOL", "data/spool"), "Temporary binary payload spool directory")
		staticDir        = flag.String("static-dir", envString("SIFT_STATIC_DIR", ""), "Optional directory of built dashboard static assets to serve at /")
		workers          = flag.Int("workers", envInt("SIFT_WORKERS", max(1, runtime.NumCPU())), "Number of background extraction workers")
		queueSize        = flag.Int("queue-size", envInt("SIFT_QUEUE_SIZE", 64), "Bounded batch job queue capacity")
		maxPayloadBytes  = flag.Int64("max-payload-bytes", envInt64("SIFT_MAX_PAYLOAD_BYTES", 256<<20), "Maximum single payload size in bytes")
		maxBatchPayloads = flag.Int("max-batch-payloads", envInt("SIFT_MAX_BATCH_PAYLOADS", 500), "Maximum payloads per batch")
		rateLimitRPM     = flag.Int("rate-limit-rpm", envInt("SIFT_RATE_LIMIT_RPM", 0), "Optional per-IP POST /v1/batches requests per minute limit (0 disables)")
		corsOrigin       = flag.String("cors-origin", envString("SIFT_CORS_ORIGIN", "http://localhost:5173"), "Allowed CORS origin(s), comma-separated or '*'")
		apiKey           = flag.String("api-key", envString("SIFT_API_KEY", ""), "Optional API key required via X-API-Key or Bearer token")
	)
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := os.MkdirAll(filepath.Dir(*dbPath), 0o750); err != nil {
		logger.Error("create db directory failed", "error", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*spoolDir, 0o750); err != nil {
		logger.Error("create spool directory failed", "error", err)
		os.Exit(1)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.OpenSQLite(rootCtx, *dbPath)
	if err != nil {
		logger.Error("open sqlite failed", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Error("close sqlite failed", "error", err)
		}
	}()

	svc, err := pipeline.NewService(st, pipeline.Config{
		SpoolDir:  *spoolDir,
		Workers:   *workers,
		QueueSize: *queueSize,
		Limits: ingest.Limits{
			MaxPayloadBytes:  *maxPayloadBytes,
			MaxBatchPayloads: *maxBatchPayloads,
		},
		Logger: logger,
	})
	if err != nil {
		logger.Error("init pipeline failed", "error", err)
		os.Exit(1)
	}

	if err := svc.Start(rootCtx); err != nil {
		logger.Error("start pipeline failed", "error", err)
		os.Exit(1)
	}

	handler := api.NewServer(svc, api.ServerConfig{
		CORSOrigin:   *corsOrigin,
		APIKey:       *apiKey,
		StaticDir:    *staticDir,
		RateLimitRPM: *rateLimitRPM,
		Logger:       logger,
	})

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("siftd listening",
			"addr", *addr,
			"docs", "/docs",
			"db", *dbPath,
			"spool", *spoolDir,
			"staticDir", *staticDir,
			"rateLimitRpm", *rateLimitRPM,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("http server error", "error", err)
		}
	case <-rootCtx.Done():
		logger.Info("shutdown signal received")
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutCtx); err != nil {
		logger.Error("http server shutdown failed", "error", err)
	}
	if err := svc.Shutdown(shutCtx); err != nil {
		logger.Error("pipeline shutdown failed", "error", err)
	}
	logger.Info("siftd stopped")
}

func defaultListenAddr() string {
	if addr := os.Getenv("SIFT_ADDR"); addr != "" {
		return addr
	}
	if port := os.Getenv("PORT"); port != "" {
		return ":" + strings.TrimPrefix(port, ":")
	}
	return ":8080"
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}
