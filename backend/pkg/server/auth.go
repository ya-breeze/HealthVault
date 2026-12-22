package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/ya-breeze/healthvault/pkg/cfaccess"
	"github.com/ya-breeze/healthvault/pkg/database"
	"github.com/ya-breeze/kin-core/auth"
	"github.com/ya-breeze/kin-core/authdb"
	"github.com/ya-breeze/kin-core/cookies"
	"gorm.io/gorm"
)

const (
	// maxLoginBodyBytes bounds the request body read before decoding, so an
	// oversized payload is rejected before any JSON parsing work.
	maxLoginBodyBytes = 4 * 1024
	// maxLoginUsernameLength bounds the username accepted for login. The
	// login limiter (login_limiter.go) retains a normalized copy of the
	// username for up to 24h and caps the number of tracked entries at
	// loginMapCeiling, but that count cap alone does not bound an entry's
	// size — without this check, an attacker submitting distinct oversized
	// usernames could still inflate the limiter's memory footprint well
	// beyond what the entry-count ceiling assumes.
	maxLoginUsernameLength = 254
)

type authHandlers struct {
	storage   database.Storage
	db        *gorm.DB
	jwtSecret []byte
	cookieCfg cookies.Config

	// cfVerifier is nil unless HCW_CF_ACCESS_TEAM_DOMAIN and HCW_CF_ACCESS_AUD
	// are both set — CFAccess (auth_cf_access.go) 404s while it is nil.
	cfVerifier *cfaccess.Verifier
	// cfEmailMap maps a verified Access identity's lower-cased email to a
	// HealthVault username. Empty unless HCW_CF_ACCESS_EMAIL_MAP is set.
	cfEmailMap map[string]string
}

// writeTooManyAttempts writes the 429 response shape shared by every
// login-limiter rejection case (real lockout, in-flight capacity, the
// process-wide verification cap, ceiling fail-closed). No cookies are set.
//
// The retry hint goes out twice on purpose: in the body for the web client,
// and as the standard Retry-After header for everything else. The widget
// this endpoint exists for refreshes unattended in the background, and HTTP
// client libraries and intermediate proxies honour the header without being
// taught this endpoint's body shape.
func writeTooManyAttempts(w http.ResponseWriter, retryAfter time.Duration) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.Itoa(ceilRetryAfter(retryAfter)))
	w.WriteHeader(http.StatusTooManyRequests)
	json.NewEncoder(w).Encode(map[string]any{ // #nosec G104 -- Best-effort response write: a write failure means that the client is gone, and no value sent here is known to fail encoding.
		"error":               "too_many_attempts",
		"retry_after_seconds": ceilRetryAfter(retryAfter),
	})
}

func (h *authHandlers) Login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBodyBytes)

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(req.Username) > maxLoginUsernameLength {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	allowed, retryAfter := admitAttempt(req.Username)
	if !allowed {
		writeTooManyAttempts(w, retryAfter)
		return
	}

	// The per-username reservation above bounds one account's attempts; this
	// bounds the bcrypt work the process will do at once for all of them.
	// Releasing the reservation on rejection is what keeps a burst from
	// leaving phantom in-flight attempts behind — verification never ran,
	// so this attempt is neither a failure nor a success.
	if !acquireVerifySlot() {
		releaseAttempt(req.Username)
		writeTooManyAttempts(w, loginCapacityRetryAfter)
		return
	}
	defer releaseVerifySlot()

	if afterAdmitHook != nil {
		afterAdmitHook()
	}

	user, err := h.storage.FindUserByName(req.Username)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			// An operational DB error (not "no such user") is not a
			// credential failure: release the reserved in-flight slot
			// without recording a failure, so a transient outage can't
			// contribute toward locking out a legitimate account.
			releaseAttempt(req.Username)
			serverError(w, r, "internal error", http.StatusInternalServerError, err)
			return
		}
		// Run the same bcrypt cost as a wrong-password 401 so an
		// unknown-username response is not measurably faster (closes a
		// username-enumeration timing oracle, per design.md).
		auth.VerifyPassword(req.Password, auth.DummyHash)
		recordFailure(req.Username)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	if !auth.VerifyPassword(req.Password, user.PasswordHash) {
		recordFailure(req.Username)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	recordSuccess(req.Username)

	accessToken, err := auth.GenerateAccessToken(user.ID, &user.FamilyID, h.jwtSecret, 15*time.Minute)
	if err != nil {
		serverError(w, r, "internal error", http.StatusInternalServerError, err)
		return
	}
	rt, err := authdb.CreateRefreshToken(h.db, user.ID, 365*24*time.Hour)
	if err != nil {
		serverError(w, r, "internal error", http.StatusInternalServerError, err)
		return
	}
	cookies.SetAccessCookie(w, accessToken, 900, h.cookieCfg)
	cookies.SetRefreshCookie(w, rt.Token, 365*24*3600, h.cookieCfg)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"}) // #nosec G104 -- Best-effort response write: a write failure means that the client is gone, and no value sent here is known to fail encoding.
}

func (h *authHandlers) Logout(w http.ResponseWriter, r *http.Request) {
	tokenStr := cookies.GetAccessToken(r)
	if tokenStr != "" {
		// Parse to get expiry for the blacklist entry; ignore errors (best-effort).
		if claims, err := auth.ParseToken(tokenStr, h.jwtSecret); err == nil {
			expiresAt := claims.RegisteredClaims.ExpiresAt.Time
			authdb.BlacklistToken(h.db, tokenStr, expiresAt) // #nosec G104 -- Residual risk: if this best-effort write fails, logout still clears cookies and the access token stays valid for up to 15 minutes; behavior predates this gate.
		}
	}
	// Revoking the refresh token is what would actually end the session: the
	// access token above expires in 15 minutes on its own, while the refresh
	// token lives for a year (Login).
	//
	// In a browser this never fires. kin-core's SetRefreshCookie scopes the
	// cookie to Path=/api/auth/refresh, so kin_refresh is not sent here and
	// GetRefreshToken returns empty. Logging out therefore leaves the refresh
	// token live for its full year, and anyone holding that value can still
	// mint a session from it.
	//
	// That is accepted, not overlooked, and it is not for want of a mechanism:
	// claims.UserID is in scope above and authdb.RevokeAllUserTokens would end
	// the session here without touching cookie scoping. It is deliberately not
	// called, because it revokes every refresh token the user holds — logging
	// out of one browser would sign them out of every other device, which for a
	// single-user deployment is a worse daily cost than the residual risk of a
	// captured token. The alternative, widening the cookie path so this handler
	// receives it, trades away the reason the credential is hard to capture at
	// all: today it is only ever transmitted to one endpoint. Owner's call,
	// recorded in idea-forge#181; revisit it there rather than here.
	//
	// The call below stays because it is correct for any caller that does
	// present the cookie, and because it starts working the day the path
	// widens. Best-effort like the blacklist write: a missing or
	// already-revoked token is not a failure the caller can act on, and logout
	// must still clear the cookies either way.
	if rtToken := cookies.GetRefreshToken(r); rtToken != "" {
		authdb.RevokeRefreshToken(h.db, rtToken) // #nosec G104 -- Preserve documented best-effort logout (Idea181); browser refresh cookie is path-scoped away from logout.
	}
	cookies.ClearAuthCookies(w, h.cookieCfg)
	w.WriteHeader(http.StatusNoContent)
}

func (h *authHandlers) Refresh(w http.ResponseWriter, r *http.Request) {
	rtToken := cookies.GetRefreshToken(r)
	if rtToken == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	newRT, err := authdb.RotateRefreshToken(h.db, rtToken, 365*24*time.Hour)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Load user to get FamilyID for the new access token.
	user, err := h.storage.FindUserByID(newRT.UserID)
	if err != nil {
		serverError(w, r, "internal error", http.StatusInternalServerError, err)
		return
	}
	accessToken, err := auth.GenerateAccessToken(user.ID, &user.FamilyID, h.jwtSecret, 15*time.Minute)
	if err != nil {
		serverError(w, r, "internal error", http.StatusInternalServerError, err)
		return
	}
	cookies.SetAccessCookie(w, accessToken, 900, h.cookieCfg)
	cookies.SetRefreshCookie(w, newRT.Token, 365*24*3600, h.cookieCfg)
	w.WriteHeader(http.StatusNoContent)
}
