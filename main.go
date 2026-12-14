// Package main implements the lightweight HTTP API required by the Npontu
// DevOps assignment.
//
// The service exposes three endpoints that the delivery pipeline depends on:
//
//	GET /          application information (name, version, environment)
//	GET /health    liveness  - process is up, used by Docker HEALTHCHECK
//	GET /readiness readiness - instance can serve traffic, used by the
//	                           staging deployment verification step
//
// Configuration is read from the environment so the same immutable image can
// run locally, in CI, and on staging:
//
//	PORT      listen port (default 9000)
//	APP_ENV   environment label reported by / (default "local")
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	appName         = "npontu-devops-assignment"
	defaultPort     = "9000"
	shutdownTimeout = 10 * time.Second
)

// version is set at build time with:
//
//	go build -ldflags "-X main.version=<tag>"
var version = "dev"

type app struct {
	environment string
	startedAt   time.Time
	// draining flips to true on shutdown so /readiness starts failing before
	// the listener closes, letting a load balancer stop sending traffic.
	draining atomic.Bool
}

type appInfo struct {
	Application   string  `json:"application"`
	Version       string  `json:"version"`
	Environment   string  `json:"environment"`
	GoVersion     string  `json:"go_version"`
	UptimeSeconds float64 `json:"uptime_seconds"`
}

type statusResponse struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
}

func main() {
	port := getenv("PORT", defaultPort)
	env := getenv("APP_ENV", "local")

	a := &app{environment: env, startedAt: time.Now()}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           logRequests(a.routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()

	slog.Info("server starting", "addr", srv.Addr, "env", env, "version", version)

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		a.draining.Store(true)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown failed", "err", err)
			os.Exit(1)
		}
		slog.Info("server stopped")
	}
}

// routes wires the endpoints. Method-specific patterns give 405 responses for
// wrong verbs and 404 for unknown paths without extra branching.
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.handleInfo)
	mux.HandleFunc("GET /health", a.handleHealth)
	mux.HandleFunc("GET /readiness", a.handleReadiness)
	return mux
}

func (a *app) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, appInfo{
		Application:   appName,
		Version:       version,
		Environment:   a.environment,
		GoVersion:     runtime.Version(),
		UptimeSeconds: time.Since(a.startedAt).Seconds(),
	})
}

// handleHealth reports liveness only. It must stay cheap and dependency-free,
// otherwise a healthy process could be restarted for an unrelated outage.
func (a *app) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok", Version: version})
}

// handleReadiness reports whether this instance should receive traffic.
func (a *app) handleReadiness(w http.ResponseWriter, r *http.Request) {
	if a.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "draining"})
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Version: version})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("write response", "err", err)
	}
}

// logRequests records one line per request. Deliberately logs no headers or
// bodies, so credentials can never leak into container or CI logs.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
