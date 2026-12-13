// Package api implements the HTTP transport, middleware, and SSE handlers for siftd.
package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/ripsim/project-sift/internal/pipeline"
)

type contextKey string

const requestIDKey contextKey = "requestID"

// ServerConfig configures HTTP middleware, static SPA serving, and security behavior.
type ServerConfig struct {
	CORSOrigin   string
	APIKey       string
	StaticDir    string
	RateLimitRPM int
	Logger       *slog.Logger
}

// Server wraps the pipeline Service as an http.Handler.
type Server struct {
	svc     *pipeline.Service
	cfg     ServerConfig
	limiter *ipRateLimiter
	handler http.Handler
}

// NewServer constructs an HTTP handler with all v1 endpoints and middleware wired.
func NewServer(svc *pipeline.Service, cfg ServerConfig) *Server {
	if cfg.CORSOrigin == "" {
		cfg.CORSOrigin = "http://localhost:5173"
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	s := &Server{
		svc:     svc,
		cfg:     cfg,
		limiter: newIPRateLimiter(cfg.RateLimitRPM),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/batches", s.withUploadRateLimit(s.handleUploadBatch))
	mux.HandleFunc("GET /v1/batches", s.handleListBatches)
	mux.HandleFunc("GET /v1/batches/{batchId}", s.handleGetBatch)
	mux.HandleFunc("GET /v1/batches/{batchId}/events", s.handleBatchEvents)
	mux.HandleFunc("GET /openapi.yaml", s.handleOpenAPI)
	mux.HandleFunc("GET /docs", s.handleSwaggerUI)
	mux.HandleFunc("GET /docs/", s.handleSwaggerUI)
	mux.HandleFunc("GET /swagger", s.handleSwaggerRedirect)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	if cfg.StaticDir != "" {
		mux.Handle("GET /", s.staticSPAHandler(cfg.StaticDir))
	}

	var h http.Handler = mux
	h = s.withAuth(h)
	h = s.withAccessLog(h)
	h = s.withCORS(h)
	h = s.withRequestID(h)
	h = s.withRecovery(h)
	s.handler = h
	return s
}

// ServeHTTP dispatches incoming HTTP requests through the configured middleware stack.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.cfg.Logger.Error("panic recovered in HTTP handler",
					"panic", rec,
					"path", r.URL.Path,
					"stack", string(debug.Stack()),
				)
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if reqID == "" || len(reqID) > 64 {
			reqID = randomRequestID()
		}
		w.Header().Set("X-Request-ID", reqID)
		ctx := r.Context()
		ctx = contextWithRequestID(ctx, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	allowed := parseAllowedOrigins(s.cfg.CORSOrigin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if allowedOrigin := matchOrigin(origin, allowed); allowedOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key, X-Request-ID")
			w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
			if allowedOrigin != "*" {
				w.Header().Add("Vary", "Origin")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	if s.cfg.APIKey == "" {
		return next
	}
	expected := []byte(s.cfg.APIKey)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions || (r.Method == http.MethodGet && s.isPublicGetRequest(r.URL.Path)) {
			next.ServeHTTP(w, r)
			return
		}

		provided := r.Header.Get("X-API-Key")
		if provided == "" {
			auth := r.Header.Get("Authorization")
			if after, ok := strings.CutPrefix(auth, "Bearer "); ok {
				provided = after
			}
		}

		if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), expected) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid API key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		reqID, _ := r.Context().Value(requestIDKey).(string)
		s.cfg.Logger.Info("http request",
			"requestId", reqID,
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"durationMs", float64(time.Since(start).Nanoseconds())/1e6,
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap allows http.NewResponseController to access underlying Flush/SetWriteDeadline.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func parseAllowedOrigins(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func matchOrigin(origin string, allowed []string) string {
	for _, a := range allowed {
		if a == "*" {
			return "*"
		}
		if origin != "" && a == origin {
			return origin
		}
	}
	if origin == "" && len(allowed) == 1 {
		return allowed[0]
	}
	return ""
}

func (s *Server) withUploadRateLimit(next http.HandlerFunc) http.HandlerFunc {
	if s.limiter == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		allowed, retryAfter := s.limiter.allow(clientIP(r), time.Now())
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "upload rate limit exceeded; retry shortly")
			return
		}
		next(w, r)
	}
}

func (s *Server) staticSPAHandler(rootDir string) http.Handler {
	absRoot, absErr := filepath.Abs(rootDir)
	indexPath := filepath.Join(absRoot, "index.html")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" {
			writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
			return
		}
		if absErr != nil {
			http.NotFound(w, r)
			return
		}

		cleanPath := path.Clean("/" + r.URL.Path)
		relPath := strings.TrimPrefix(cleanPath, "/")
		if relPath == "" {
			relPath = "index.html"
		}

		target := filepath.Join(absRoot, filepath.FromSlash(relPath))
		relCheck, relErr := filepath.Rel(absRoot, target)
		if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			http.NotFound(w, r)
			return
		}

		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if cleanPath == "/" || cleanPath == "/index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFile(w, r, target)
			return
		}

		if strings.HasPrefix(cleanPath, "/assets/") {
			http.NotFound(w, r)
			return
		}

		if info, err := os.Stat(indexPath); err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, indexPath)
	})
}

func (s *Server) isPublicGetRequest(p string) bool {
	if isPublicGetPath(p) {
		return true
	}
	if s.cfg.StaticDir != "" && !strings.HasPrefix(p, "/v1/") && p != "/v1" && p != "/metrics" {
		return true
	}
	return false
}

func isPublicGetPath(p string) bool {
	switch p {
	case "/healthz", "/docs", "/docs/", "/swagger", "/openapi.yaml":
		return true
	default:
		return false
	}
}

func randomRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_fallback"
	}
	return "req_" + hex.EncodeToString(b[:])
}
