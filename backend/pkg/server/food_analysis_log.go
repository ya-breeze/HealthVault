package server

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/ya-breeze/healthvault/pkg/database"
	"github.com/ya-breeze/healthvault/pkg/vision"
)

// logAnalysisFailure records a failed meal analysis. It logs the meal ID, provider,
// provider status code, error type and a short cause. It never logs the meal text,
// the hint, image data or a provider answer body.
func (h *foodHandlers) logAnalysisFailure(op string, meal *database.FoodMeal, err error) {
	provider := "unknown"
	if _, ok := h.vision.(*vision.OpenAIClient); ok {
		provider = "openai"
	} else if h.vision != nil {
		provider = fmt.Sprintf("%T", h.vision)
	}
	var typ, text string
	status := 0
	var apiErr *vision.APIError
	if errors.As(err, &apiErr) {
		typ, status, text = "vision.APIError", apiErr.Status, "provider returned an error"
	} else {
		typ, text = safeCause(err)
	}
	slog.Error("meal analysis failed", "op", op, "meal_id", meal.ID, "provider", provider,
		"status_code", status, "error_type", typ, "cause", text)
}
