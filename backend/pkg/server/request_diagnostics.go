package server

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type diagnosticResponse struct {
	http.ResponseWriter
	code int
}

func (w *diagnosticResponse) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
		w.ResponseWriter.WriteHeader(code)
	}
}
func (w *diagnosticResponse) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(p)
}
func (w *diagnosticResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Correlate API requests without logging literal URLs, queries, headers or response bodies.
func RequestDiagnostics(logger *slog.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			isAPI := strings.HasPrefix(r.URL.Path, "/api/")
			if !isAPI && !strings.HasPrefix(r.URL.Path, "/webhook/") {
				next.ServeHTTP(w, r)
				return
			}
			id, err := uuid.Parse(r.Header.Get("X-Request-ID"))
			if err != nil || id == uuid.Nil {
				id = uuid.New()
			}
			if isAPI {
				w.Header().Set("X-Request-ID", id.String())
			}
			start := time.Now()
			out := &diagnosticResponse{ResponseWriter: w}
			cause := &causeHolder{}
			next.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), causeKey{}, cause)))
			route := "unmatched"
			if current := mux.CurrentRoute(r); current != nil {
				if tmpl, err := current.GetPathTemplate(); err == nil {
					route = tmpl
				}
			}
			code := out.code
			if code == 0 {
				code = 200
			}
			if code >= 500 {
				typ, text := safeCause(cause.err)
				logger.Error("request failed", "request_id", id.String(), "method", r.Method, "route", route, "status", code, "error_type", typ, "cause", text)
			}
			if !isAPI {
				return
			}
			logger.Info("api request", "request_id", id.String(), "method", r.Method, "route", route, "status", code, "duration_ms", time.Since(start).Milliseconds())
		})
	}
}

type causeKey struct{}

// causeHolder carries the cause of a 5xx answer from a handler to RequestDiagnostics.
type causeHolder struct{ err error }

// serverError answers with status and msg, and records err so that RequestDiagnostics
// logs it. The client sees only msg.
func serverError(w http.ResponseWriter, r *http.Request, msg string, status int, err error) {
	if h, ok := r.Context().Value(causeKey{}).(*causeHolder); ok && h.err == nil {
		h.err = err
	}
	http.Error(w, msg, status)
}

// safeCause returns the error type and a short, single-line text. A *url.Error keeps its
// operation and inner error but never the URL.
func safeCause(err error) (typ, text string) {
	if err == nil {
		return "none", ""
	}
	typ = fmt.Sprintf("%T", err)
	var ue *url.Error
	if errors.As(err, &ue) {
		typ = fmt.Sprintf("%T", ue.Err)
		text = ue.Op + ": " + ue.Err.Error()
	} else {
		text = err.Error()
	}
	text = dropQuoted(strings.Join(strings.Fields(text), " "))
	if len(text) > 300 {
		text = strings.ToValidUTF8(text[:300], "") + "..."
	}
	return typ, text
}

var quotedText = regexp.MustCompile(`"(?:\\.|[^"\\])*"?`)

// dropQuoted removes double-quoted text. Conversion and parse errors quote the
// rejected value there, and that value can be health data.
func dropQuoted(text string) string { return quotedText.ReplaceAllString(text, `"..."`) }
