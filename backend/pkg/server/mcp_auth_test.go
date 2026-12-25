package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireBearerToken(t *testing.T) {
	tests := []struct {
		name       string
		configured string
		headers    []string
		wantStatus int
		wantCalls  int
	}{
		{"unset token", "", []string{"Bearer "}, http.StatusServiceUnavailable, 0},
		{"missing header", "valid-token", nil, http.StatusUnauthorized, 0},
		{"empty header", "valid-token", []string{""}, http.StatusUnauthorized, 0},
		{"scheme only", "valid-token", []string{"Bearer "}, http.StatusUnauthorized, 0},
		{"token without scheme", "valid-token", []string{"valid-token"}, http.StatusUnauthorized, 0},
		{"other scheme", "valid-token", []string{"Basic valid-token"}, http.StatusUnauthorized, 0},
		{"lowercase scheme", "valid-token", []string{"bearer valid-token"}, http.StatusUnauthorized, 0},
		{"wrong token of same length", "valid-token", []string{"Bearer wrong-token"}, http.StatusUnauthorized, 0},
		{"token prefix", "valid-token", []string{"Bearer valid"}, http.StatusUnauthorized, 0},
		{"token with suffix", "valid-token", []string{"Bearer valid-token2"}, http.StatusUnauthorized, 0},
		{"correct token", "valid-token", []string{"Bearer valid-token"}, http.StatusNoContent, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			handler := requireBearerToken(tt.configured, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			for _, value := range tt.headers {
				req.Header.Add("Authorization", value)
			}
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, req)
			if resp.Code != tt.wantStatus || calls != tt.wantCalls {
				t.Fatalf("status=%d calls=%d, want status=%d calls=%d", resp.Code, calls, tt.wantStatus, tt.wantCalls)
			}
		})
	}
}
