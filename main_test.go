package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestApp() *app {
	return &app{environment: "test", startedAt: time.Now().Add(-90 * time.Second)}
}

func serve(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not valid JSON (%q): %v", rec.Body.String(), err)
	}
	return body
}

// TestEndpoints checks the status code and response contract of every route.
func TestEndpoints(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantFields map[string]string
	}{
		{
			name:       "application info",
			path:       "/",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{
				"application": appName,
				"version":     version,
				"environment": "test",
			},
		},
		{
			name:       "health",
			path:       "/health",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{"status": "ok", "version": version},
		},
		{
			name:       "readiness",
			path:       "/readiness",
			wantStatus: http.StatusOK,
			wantFields: map[string]string{"status": "ready", "version": version},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, newTestApp().routes(), http.MethodGet, tt.path)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want JSON", ct)
			}

			body := decodeJSON(t, rec)
			for field, want := range tt.wantFields {
				got, ok := body[field]
				if !ok {
					t.Fatalf("response missing field %q: %v", field, body)
				}
				if got != want {
					t.Errorf("%s = %v, want %v", field, got, want)
				}
			}
		})
	}
}

// TestInfoReportsUptimeAndRuntime covers the two computed fields.
func TestInfoReportsUptimeAndRuntime(t *testing.T) {
	body := decodeJSON(t, serve(t, newTestApp().routes(), http.MethodGet, "/"))

	uptime, ok := body["uptime_seconds"].(float64)
	if !ok {
		t.Fatalf("uptime_seconds is not a number: %v", body["uptime_seconds"])
	}
	if uptime < 90 {
		t.Errorf("uptime_seconds = %v, want >= 90", uptime)
	}
	if goVersion, _ := body["go_version"].(string); goVersion == "" {
		t.Error("go_version is empty")
	}
}

// TestReadinessFailsWhileDraining proves the shutdown drain path works, which
// is what stops a load balancer routing traffic to a closing instance.
func TestReadinessFailsWhileDraining(t *testing.T) {
	a := newTestApp()
	a.draining.Store(true)

	rec := serve(t, a.routes(), http.MethodGet, "/readiness")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if got := decodeJSON(t, rec)["status"]; got != "draining" {
		t.Errorf("status = %v, want draining", got)
	}
}

// TestRejectsUnsupportedMethods and TestUnknownPaths enforce the 405/404
// contract: a wrong verb on a real route must not return 200 or 404.
func TestRejectsUnsupportedMethods(t *testing.T) {
	for _, path := range []string{"/", "/health", "/readiness"} {
		rec := serve(t, newTestApp().routes(), http.MethodPost, path)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want %d", path, rec.Code, http.StatusMethodNotAllowed)
		}
	}
}

func TestGetenv(t *testing.T) {
	t.Setenv("TEST_VAR_SET", "value")
	if got := getenv("TEST_VAR_SET", "fallback"); got != "value" {
		t.Errorf("getenv set = %q, want value", got)
	}
	if got := getenv("TEST_VAR_UNSET", "fallback"); got != "fallback" {
		t.Errorf("getenv unset = %q, want fallback", got)
	}
}

// TestLogRequestsPassesThrough ensures the logging middleware does not alter
// the response it wraps.
func TestLogRequestsPassesThrough(t *testing.T) {
	rec := serve(t, logRequests(newTestApp().routes()), http.MethodGet, "/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := decodeJSON(t, rec)["status"]; got != "ok" {
		t.Errorf("status = %v, want ok", got)
	}
}

func TestUnknownPaths(t *testing.T) {
	for _, path := range []string{"/does-not-exist", "/health/extra", "/readiness/"} {
		rec := serve(t, newTestApp().routes(), http.MethodGet, path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}
}
