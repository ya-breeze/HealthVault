package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/ya-breeze/healthvault/pkg/database"
	"github.com/ya-breeze/healthvault/pkg/ingest"
)

const webhookTokenHeader = "X-HCW-Webhook-Token" // #nosec G101 -- This public HTTP header name is a protocol identifier, not a credential value.

// requireWebhookToken rejects requests before the handler can inspect a user
// or payload. An unset server token disables the endpoint.
func requireWebhookToken(token string, next http.Handler) http.Handler {
	configured := token != "" && strings.TrimSpace(token) == token
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !configured {
			http.Error(w, "webhook not configured", http.StatusServiceUnavailable)
			return
		}
		values := r.Header.Values(webhookTokenHeader)
		if len(values) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		presented := sha256.Sum256([]byte(values[0]))
		if subtle.ConstantTimeCompare(presented[:], expected[:]) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func webhookHandler(storage database.Storage) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		username := mux.Vars(r)["username"]
		user, err := storage.FindUserByName(username)
		if err != nil {
			http.Error(w, "unknown user", http.StatusNotFound)
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 20<<20))
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}

		var p ingest.PayloadJSON
		if err := json.Unmarshal(body, &p); err != nil {
			slog.Error("webhook JSON parse error", "user", username, "err", err)
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}

		payloadID := uuid.New()
		wp := &database.WebhookPayload{
			UserID:     user.ID,
			ReceivedAt: time.Now().UTC(),
			AppVersion: p.AppVersion,
			Raw:        string(body),
		}
		wp.ID = payloadID
		wp.FamilyID = user.FamilyID
		if ts, err := time.Parse(time.RFC3339Nano, p.Timestamp); err == nil {
			wp.PayloadTs = ts
		}
		if err := storage.SaveWebhookPayload(wp); err != nil {
			slog.Error("save webhook payload", "err", err)
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}

		if err := ingest.Process(storage.DB(), user.ID, user.FamilyID, payloadID, &p); err != nil {
			slog.Error("ingest", "err", err)
			// Don't fail — payload is saved, ingest errors are non-fatal
		}

		w.WriteHeader(http.StatusNoContent)
	}
}
