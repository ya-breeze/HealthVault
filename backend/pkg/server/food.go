package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ya-breeze/healthvault/pkg/database"
	"github.com/ya-breeze/healthvault/pkg/off"
	photostorage "github.com/ya-breeze/healthvault/pkg/storage"
	"github.com/ya-breeze/healthvault/pkg/usda"
	"github.com/ya-breeze/healthvault/pkg/vision"
)

// foodHandlers bundles the dependencies shared by the food logging HTTP
// handlers: /api/food/* and the photo-backed record types.
type foodHandlers struct {
	storage database.Storage
	usda    *usda.Index // nil if no import has run yet
	off     *off.Index  // nil if no import has run yet
	photos  *photostorage.Store

	vision         vision.Client
	maxUploadBytes int64
	visionTimeout  time.Duration
	adviceMu       sync.Mutex
}

// defaultMaxUploadBytes and defaultVisionTimeout mirror config.go's own
// viper defaults, so a foodHandlers built without WithVision (any test that
// doesn't exercise CreateMeal) still fails safe rather than rejecting every
// upload as oversized against a zero-value limit.
const (
	defaultMaxUploadBytes = 10 * 1024 * 1024
	defaultVisionTimeout  = 60 * time.Second
)

// NewFoodHandlers builds the food logging handler bundle. usdaIndex may be
// nil if no import has run yet; the handlers degrade rather than fail.
// vision defaults to vision.Unconfigured{} — call WithVision to set a real
// client and non-default upload limits; tests that don't exercise the photo
// upload/analysis pipeline can skip that call entirely.
func NewFoodHandlers(storage database.Storage, usdaIndex *usda.Index, uploadsDir string) *foodHandlers {
	return &foodHandlers{
		storage:        storage,
		usda:           usdaIndex,
		photos:         photostorage.New(uploadsDir),
		vision:         vision.Unconfigured{},
		maxUploadBytes: defaultMaxUploadBytes,
		visionTimeout:  defaultVisionTimeout,
	}
}

// WithVision sets the vision client and upload limits used by CreateMeal.
func (h *foodHandlers) WithVision(client vision.Client, maxUploadBytes int64, visionTimeout time.Duration) *foodHandlers {
	h.vision = client
	h.maxUploadBytes = maxUploadBytes
	h.visionTimeout = visionTimeout
	return h
}

// WithOFF sets the Open Food Facts index used by candidate resolution.
// offIndex may be nil if no import has run yet; handlers degrade to
// USDA-only rather than fail. A separate builder method, not a
// NewFoodHandlers parameter, so the many existing call sites that don't
// exercise OFF-specific behavior don't all need updating.
func (h *foodHandlers) WithOFF(offIndex *off.Index) *foodHandlers {
	h.off = offIndex
	return h
}

// FoodSearchResult is one candidate returned by GET /api/food/search: either
// the user's own custom food or a USDA reference food.
type FoodSearchResult struct {
	Source       string     `json:"source"` // "custom" or "usda"
	CustomFoodID *uuid.UUID `json:"custom_food_id,omitempty"`
	FdcID        *int64     `json:"fdc_id,omitempty"`
	Name         string     `json:"name"`
	// CanonicalName is the English identity of a "custom" result whose
	// Display Name is non-English — see openspec/specs/food-nutrition-logging
	// "Food Item and Custom Food Carry a Canonical Name", which requires it in
	// any response already carrying the record's name. Always empty for "usda"
	// results: a USDA description is already the food's English identity, so
	// there is no second name to carry. Found in code review.
	CanonicalName string                   `json:"canonical_name,omitempty"`
	Profile       database.NutrientProfile `json:"profile"`
}

// FoodSearchResponse is the body of GET /api/food/search.
type FoodSearchResponse struct {
	Results []FoodSearchResult `json:"results"`
	// USDAUnavailable is set when no USDA import has run yet, so an empty
	// Results is distinguishable from "nothing matched".
	USDAUnavailable bool `json:"usda_unavailable,omitempty"`
	// TranslatedQuery is the USDA-vocabulary term actually used to search,
	// when it differs from the literal query the caller typed — see
	// openspec/changes/multilingual-food-search. Omitted when the search
	// resolved via an exact custom-food match, translation was never
	// attempted (no USDA index), it was attempted but failed or timed out,
	// or the translated term is the same as what the caller typed.
	TranslatedQuery string `json:"translated_query,omitempty"`
}

// Search handles GET /api/food/search?q=&preparation=&state=&refresh=. A
// custom food whose name exactly matches (case-insensitive) wins outright
// and is returned alone; otherwise the query is translated to USDA
// vocabulary (via a per-user cache, refreshed on request) before falling
// through to the USDA candidate shortlist. See
// openspec/changes/multilingual-food-search/design.md.
func (h *foodHandlers) Search(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFromCtx(r)
	if claims == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	name := strings.TrimSpace(r.URL.Query().Get("q"))
	if name == "" {
		writeJSON(w, FoodSearchResponse{Results: []FoodSearchResult{}})
		return
	}

	// Compared with strings.EqualFold rather than a SQL LOWER() predicate:
	// SQLite's built-in lower() only case-folds ASCII, so a stored non-ASCII
	// name (e.g. Cyrillic "Овсянка") would never match a same-name,
	// different-case query and would incorrectly fall through to
	// translation. Found in PR review (Codex).
	customFoods, err := h.customFoodsForUser(claims.UserID)
	if err != nil {
		serverError(w, r, "search error", http.StatusInternalServerError, err)
		return
	}
	for _, custom := range customFoods {
		if strings.EqualFold(custom.Name, name) {
			id := custom.ID
			writeJSON(w, FoodSearchResponse{Results: []FoodSearchResult{{
				Source:        "custom",
				CustomFoodID:  &id,
				Name:          custom.Name,
				CanonicalName: custom.CanonicalName,
				Profile:       custom.Profile(),
			}}})
			return
		}
	}

	if h.usda == nil {
		writeJSON(w, FoodSearchResponse{Results: []FoodSearchResult{}, USDAUnavailable: true})
		return
	}

	normalized := strings.ToLower(name)
	refresh := r.URL.Query().Get("refresh") == "true"
	sameOrigin := isSameOriginRequest(r)
	searchName := name
	var translatedQuery string

	if !refresh {
		var cached database.FoodSearchTranslation
		cacheErr := h.storage.DB().
			Where("user_id = ? AND original_query = ?", claims.UserID, normalized).
			First(&cached).Error
		switch {
		case cacheErr == nil:
			searchName = cached.TranslatedQuery
			translatedQuery = cached.TranslatedQuery
		case errors.Is(cacheErr, gorm.ErrRecordNotFound):
			if sameOrigin {
				if t, ok := h.translateAndCache(r.Context(), claims.UserID, FamilyIDFromCtx(r), normalized, name); ok {
					searchName = t
					translatedQuery = t
				}
			}
		default:
			serverError(w, r, "search error", http.StatusInternalServerError, cacheErr)
			return
		}
		if translatedQuery != "" && strings.EqualFold(strings.TrimSpace(translatedQuery), normalized) {
			translatedQuery = ""
		}
	} else if sameOrigin {
		if t, ok := h.translateAndCache(r.Context(), claims.UserID, FamilyIDFromCtx(r), normalized, name); ok {
			searchName = t
			translatedQuery = t
		}
	}

	term := usda.QueryFor(searchName, r.URL.Query().Get("preparation"), r.URL.Query().Get("state"))
	foods, err := h.usda.Search(term, usda.DefaultCandidates)
	if err != nil {
		if errors.Is(err, usda.ErrNoDatabase) {
			writeJSON(w, FoodSearchResponse{Results: []FoodSearchResult{}, USDAUnavailable: true})
			return
		}
		serverError(w, r, "search error", http.StatusInternalServerError, err)
		return
	}

	results := make([]FoodSearchResult, 0, len(foods))
	for _, f := range foods {
		fdcID := f.FdcID
		results = append(results, FoodSearchResult{
			Source:  "usda",
			FdcID:   &fdcID,
			Name:    f.Description,
			Profile: f.Profile,
		})
	}
	writeJSON(w, FoodSearchResponse{Results: results, TranslatedQuery: translatedQuery})
}

// translateAndCache calls the vision client's Translate within the shared
// vision timeout and, on success, upserts the per-user cache row for
// (userID, normalized). On any failure — unconfigured, an API error, a
// timeout, or a failed cache write — it logs and returns ok=false: the
// caller falls back to searching with the literal query, and the response
// never reports a term as translated unless it was actually persisted. A
// failed cache write is treated the same as a translation failure (rather
// than ok=true with a warning) so a refresh's response can never claim a
// term that the next plain search won't find cached, and so a failed
// refresh still leaves any existing cached row exactly as it was.
func (h *foodHandlers) translateAndCache(
	ctx context.Context, userID, familyID uuid.UUID, normalized, original string,
) (translated string, ok bool) {
	tctx, cancel := context.WithTimeout(ctx, h.visionTimeout)
	defer cancel()

	result, err := h.vision.Translate(tctx, original)
	if err != nil {
		slog.Warn("food search translation failed, falling back to literal query",
			"err", err, "user_id", userID)
		return "", false
	}
	result = strings.TrimSpace(result)
	if result == "" {
		slog.Warn("food search translation returned an empty result, falling back to literal query",
			"user_id", userID)
		return "", false
	}

	row := database.FoodSearchTranslation{UserID: userID, OriginalQuery: normalized, TranslatedQuery: result}
	row.ID = uuid.New()
	row.FamilyID = familyID
	if err := h.storage.DB().Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "original_query"}},
		DoUpdates: clause.AssignmentColumns([]string{"translated_query", "updated_at"}),
	}).Create(&row).Error; err != nil {
		slog.Warn("failed to cache food search translation, falling back to literal query",
			"err", err, "user_id", userID)
		return "", false
	}
	return result, true
}

// isSameOriginRequest reports whether the browser-set Sec-Fetch-Site header
// (sent by all modern browsers and not spoofable by page-level JavaScript,
// unlike Origin/Referer) indicates this request originated from this exact
// origin. Used to guard the only side effects a GET carries in this handler —
// a translation call and its cache write — against being triggered by a page
// riding the caller's SameSite=Lax session cookie: HealthVault's cookies are
// host-scoped, not port-scoped, and this host runs sibling apps on other
// ports (see the truenas environment's port table), so `same-site` (a
// different port or subdomain on the same host) is just as untrusted here as
// `cross-site` — as is `none` (a direct navigation, which this endpoint is
// never legitimately reached by). A missing header (older browsers,
// non-browser API clients, this project's own backend tests) is treated as
// same-origin: every modern browser sends this header today, so its absence
// signals a non-browser caller, not the browser-driven attack this guards
// against. This is a targeted mitigation for this endpoint's specific
// cost/write surface, not a general CSRF framework for the API.
func isSameOriginRequest(r *http.Request) bool {
	v := r.Header.Get("Sec-Fetch-Site")
	return v == "" || v == "same-origin"
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, v)
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) // #nosec G104 -- Best-effort response write: a write failure means that the client is gone, and no value sent here is known to fail encoding.
}
