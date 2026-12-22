package server

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/ya-breeze/healthvault/pkg/database"
	"github.com/ya-breeze/healthvault/pkg/vision"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestRequestDiagnosticsLogsServerErrorCause(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	r := mux.NewRouter()
	r.Use(RequestDiagnostics(logger))
	r.HandleFunc("/api/things/{id}", func(w http.ResponseWriter, req *http.Request) {
		cause := &url.Error{Op: "Get", URL: "https://x.example/p?token=SECRET123", Err: errors.New("connection refused")}
		serverError(w, req, "query error", http.StatusInternalServerError, fmt.Errorf("lookup: %w", cause))
	})
	r.HandleFunc("/api/plain", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	r.HandleFunc("/api/missing", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/api/things/42?q=private", nil))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "refused") {
		t.Fatalf("client response changed: %d %q", rec.Code, rec.Body.String())
	}
	out := buf.String()
	for _, want := range []string{"request failed", "method=GET", "route=/api/things/{id}", "status=500", "connection refused"} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"SECRET123", "q=private", "x.example"} {
		if strings.Contains(out, bad) {
			t.Errorf("log leaks %q:\n%s", bad, out)
		}
	}

	buf.Reset()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/plain", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/missing", nil))
	out = buf.String()
	if strings.Count(out, "request failed") != 1 || !strings.Contains(out, "status=502") {
		t.Errorf("want exactly one failure line for the 502:\n%s", out)
	}
}

func TestLogAnalysisFailureHasNoMealContent(t *testing.T) {
	buf := captureSlog(t)
	h := &foodHandlers{vision: &vision.OpenAIClient{}}
	meal := &database.FoodMeal{Description: "SECRET MEAL TEXT", PhotoPath: "u/meal/x.jpg"}
	meal.ID = uuid.New()
	h.logAnalysisFailure("analyze", meal, fmt.Errorf("wrap: %w", &vision.APIError{Status: 429}))
	out := buf.String()
	for _, want := range []string{"meal analysis failed", meal.ID.String(), "provider=openai", "status_code=429", "error_type=vision.APIError"} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET MEAL TEXT") {
		t.Errorf("log leaks meal text:\n%s", out)
	}
}
