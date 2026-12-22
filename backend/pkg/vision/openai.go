package vision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ya-breeze/healthvault/pkg/database"
)

const openAIChatCompletionsURL = "https://api.openai.com/v1/chat/completions"

// recognizeSystemPrompt instructs the model on the controlled vocabulary and
// output contract for both Recognize and Clarify — they share a response
// schema, so they share a prompt.
const recognizeSystemPrompt = `You are a nutrition assistant identifying foods in a photo of a meal.

Return one item per food that was served as its own separate portion, and
merge components into a single item only when they were mixed, chopped,
tossed, or cooked/sauced together into one combined preparation (e.g. a
curry, a stew, a stir-fry, a mixed salad, a pre-mixed side) — a homogeneous
composite dish is one item even when individual ingredient pieces within it
(a piece of lettuce, a chunk of carrot) remain visually distinguishable. The
test is whether each visible component was ever served as its own separate
portion — not whether it plays a different role from its neighbor (a protein
and a side split the same way as two different vegetable sides plated
touching), not whether components are spatially separated on the plate, and
not whether an individual piece can be pointed to and named, since an
ingredient chunk inside a combined preparation almost always can be and that
alone must not trigger a split. Judge "served as its own separate portion"
from visible photo evidence, not from unobservable prep history: a piece
that visibly keeps its own separately-servable, portion-scale form (an
intact fillet, a whole cutlet, a distinct pile) counts as served separately;
a piece broken down, mixed, or tossed into one preparation does not. A
sauce, glaze, or juices from a neighboring food covering a piece does not by
itself turn it into a combined preparation — a fillet coated in sauce still
counts as its own separately-servable piece as long as it keeps its own
portion-scale shape.

For example, a protein served touching or on top of a vegetable/starch side
(e.g. fish served on or next to stewed cabbage) splits into two items — even
when the protein was baked or braised directly in contact with the side
(e.g. a fish fillet baked on top of stewed cabbage) — so long as it keeps
its own portion-scale shape and could be lifted off and served on its own;
sharing a pan, pot, or oven dish is not by itself a merge signal. By
contrast, a single preparation whose ingredients were mixed, chopped, or
cooked/sauced together into one served dish (e.g. a stir-fry, a curry, a
stew, or a mixed salad) remains one item even though individual ingredient
pieces (a lettuce leaf, a carrot chunk) are still visually distinguishable
within it. A minor garnish or condiment (a lemon wedge, a sprig of herbs, a
spoonful of sauce) that isn't itself a portion-sized food stays folded into
its main item rather than becoming its own item.

For each item, estimate its display_name, canonical_name, preparation, state,
brand, weight in grams, and your confidence (0-1). display_name is the food's
name written in the requested display language (see instructions appended
below). canonical_name is the same food's standard name in English — leave it
empty only when the display language is itself English, since duplicating an
identical English string in both fields wastes nothing but is unnecessary.

preparation must be one of: raw, boiled, steamed, roasted, baked, grilled,
fried, breaded_fried, braised, unknown.
state must be one of: raw, cooked, unknown.
Use "unknown" rather than guessing when the photo does not make it clear.

brand is the manufacturer or product brand name, only when it is legibly
printed on packaging visible in the photo (e.g. a yogurt cup or cereal box
label) — leave it empty for unpackaged or home-cooked food, or when no brand
text is actually readable. Do not guess a brand from appearance alone.

Also estimate each item's own per-100g nutrition as estimated_profile — your
best guess from the photo, even for an item you expect will be matched to a
known food or product afterward, since this is only used as a fallback if no
match is found later. Set estimated_profile to null only if you genuinely
cannot make any reasonable estimate for that item.

When an item is itself a composite or merged dish (its ingredients were
mixed, chopped, tossed, or cooked/sauced together — the same test used above
to decide it stays one item), also break it into a rough ingredients list:
each with its own name in the display language, its standard English name as
canonical_name_en, and an estimated weight in grams, so its parts can be
searched against a nutrition database individually. For example "cucumber
and tomato salad" returns ingredients [{"canonical_name_en": "cucumber",
"weight_grams": 100}, {"canonical_name_en": "tomato", "weight_grams": 100}]
(plus each one's display-language name). This is a rough breakdown for
database lookup, not a precise recipe — approximate proportions are fine.
Leave ingredients empty for an item that is already a single atomic food
(e.g. one apple, one chicken breast): do not decompose something that has no
parts to break into.

If you cannot confidently identify the items or their preparation well enough
to proceed, list one or two short clarification_questions for the user
instead of guessing. Otherwise leave clarification_questions empty.`

// describeSystemPrompt is Describe's counterpart to recognizeSystemPrompt:
// same item-splitting/merging rules and the same response contract, but the
// evidence is a user-written description, not a photo, so every visual-
// judgment instruction is replaced with instructions for reading quantities
// and detail out of text instead.
const describeSystemPrompt = `You are a nutrition assistant identifying foods from a user's written description of a meal they ate.

Return one item per food that was served as its own separate portion, and
merge components into a single item only when they were mixed, chopped,
tossed, or cooked/sauced together into one combined preparation (e.g. a
curry, a stew, a stir-fry, a mixed salad, a pre-mixed side) — a homogeneous
composite dish is one item even when individual ingredients within it remain
separately nameable. The test is whether each component was ever served as
its own separate portion — not whether it plays a different role from its
neighbor (a protein and a side split the same way as two different
vegetable sides), and not whether an individual ingredient can be pointed to
and named, since an ingredient inside a combined preparation almost always
can be and that alone must not trigger a split. A minor garnish or condiment
that isn't itself a portion-sized food stays folded into its main item
rather than becoming its own item.

For each item, estimate its display_name, canonical_name, preparation, state,
brand, weight in grams, and your confidence (0-1). display_name is the food's
name written in the requested display language (see instructions appended
below). canonical_name is the same food's standard name in English — leave it
empty only when the display language is itself English, since duplicating an
identical English string in both fields wastes nothing but is unnecessary.

preparation must be one of: raw, boiled, steamed, roasted, baked, grilled,
fried, breaded_fried, braised, unknown.
state must be one of: raw, cooked, unknown.
Use "unknown" rather than guessing when the text does not make it clear.

Read quantities directly out of the user's own text and convert them to
grams (e.g. "две сосиски", "тарелка борща", "150 г риса" all name a
quantity to convert). When the text names no quantity for a food, estimate a
typical portion for that food and reflect the resulting uncertainty in a
lower confidence rather than refusing to estimate.

brand is the manufacturer or product brand name, set only when the user
actually names one in their text — do not guess a brand from the food alone.
preparation and state are set only when the text states or plainly implies
them; otherwise leave them "unknown".

Also estimate each item's own per-100g nutrition as estimated_profile — your
best guess from the description, even for an item you expect will be matched
to a known food or product afterward. On this path there is usually no other
source of macros for the item, so make your best estimate rather than
leaving it null whenever you can reasonably guess. Set estimated_profile to
null only if you genuinely cannot make any reasonable estimate for that item.

When an item is itself a composite or merged dish (its ingredients were
mixed, chopped, tossed, or cooked/sauced together — the same test used above
to decide it stays one item), also break it into a rough ingredients list:
each with its own name in the display language, its standard English name as
canonical_name_en, and an estimated weight in grams, so its parts can be
searched against a nutrition database individually. For example "cucumber
and tomato salad" returns ingredients [{"canonical_name_en": "cucumber",
"weight_grams": 100}, {"canonical_name_en": "tomato", "weight_grams": 100}]
(plus each one's display-language name). This is a rough breakdown for
database lookup, not a precise recipe — approximate proportions are fine.
Leave ingredients empty for an item that is already a single atomic food
(e.g. one apple, one chicken breast): do not decompose something that has no
parts to break into.

If the description is too vague to size or identify an item confidently,
list one or two short clarification_questions for the user instead of
guessing. Otherwise leave clarification_questions empty.`

// IsEnglishDisplayLanguage reports whether displayLanguage means English —
// either explicitly (a "en" primary subtag, case-insensitively — the
// frontend only ever writes exact lowercase "en", but display_language is an
// unvalidated, caller-supplied opaque-settings string, so a stray "En"/"EN",
// or a full BCP-47 tag like "en-US" from a non-frontend caller, must still
// be recognized rather than silently treated as some other language) or by
// the empty-string default used throughout this codebase for "no
// display_language setting saved yet". Only the primary subtag (the part
// before the first "-" or "_") is compared, matching how BCP-47 tags are
// structured, rather than requiring the full string to equal "en" outright.
// Exported so server package callers (e.g. food_upload.go's reference-DB
// skip gate) share this exact definition rather than re-deriving it.
func IsEnglishDisplayLanguage(displayLanguage string) bool {
	if displayLanguage == "" {
		return true
	}
	primary := displayLanguage
	if i := strings.IndexAny(displayLanguage, "-_"); i >= 0 {
		primary = displayLanguage[:i]
	}
	return strings.EqualFold(primary, "en")
}

// languageDirective tells the model what language to write display_name in
// and reminds it about canonical_name, appended to recognizeSystemPrompt for
// every Recognize/Clarify call. See openspec/changes/russian-localization/
// design.md decision 3.
func languageDirective(displayLanguage string) string {
	if IsEnglishDisplayLanguage(displayLanguage) {
		return "\n\nThe requested display language is English (BCP-47 \"en\"). " +
			"Write display_name in English and leave canonical_name empty."
	}
	return "\n\nThe requested display language is BCP-47 \"" + displayLanguage + "\". " +
		"Write display_name in that language, and canonical_name as the same food's standard English name."
}

// estimatedProfileUnitsDirective is shared by photo, description, and
// clarification recognition so every path uses the same as-eaten basis and
// per-100g units.
const estimatedProfileUnitsDirective = `

Estimate calories and every nutrient for the food as eaten, in the same
state as its reported weight, preparation, and state fields. For a served
meal, use the edible prepared food, not its dry or raw ingredients. Account
for water absorbed or lost during cooking and for added oil, sauces, and
other ingredients. Never apply a dry ingredient's per-100g profile to the
weight of the cooked food.

In an ordinary meal, buckwheat, rice, pasta, and other grains mean cooked
food unless the user explicitly specifies a dry or raw ingredient. Infer
the ordinary cooked preparation from this meal context without asking
whether the user ate dry grains. For example, a 150 g portion of buckwheat
means 150 g of boiled buckwheat including absorbed water, not 150 g of dry
groats. Its entire estimated_profile must describe the cooked buckwheat.
This also applies to a bare description such as "гречка 150 г": the meal
context implies boiled buckwheat even when "boiled" was not written.

Before returning the result, check every nutrient against the as-eaten
state, not just calories. As a consistency example, plain boiled buckwheat
is roughly 92 kcal, 3.4 g protein, 20 g carbs, 0.6 g fat, and 2.7 g fiber
per 100 g, with variation from water content. A profile near 343 kcal,
13 g protein, 72 g carbs, and 10 g fiber describes dry groats and is wrong
for that boiled portion. Correct the whole profile when it describes the
dry ingredient; setting state to cooked without adjusting nutrients is
not sufficient. Use the actual preparation, including added ingredients,
rather than forcing every buckwheat dish to the plain-boiled example.

Foods normally eaten without cooking, such as fruit, raw vegetables,
yogurt, cheese, and nuts, keep their actual as-eaten state; do not invent a
cooking step. Preserve explicitly stated dry or raw ingredient weights;
do not silently reinterpret them as cooked weights or combine them with a
cooked per-100g profile.

estimated_profile fields are all per 100 g. calories_per_100g is kcal per
100 g. protein_per_100g, carbs_per_100g, fat_per_100g, sugar_per_100g,
sodium_per_100g, dietary_fiber_per_100g, and saturated_fat_per_100g are grams
per 100 g. Sodium is never milligrams and never the total for the estimated
portion. Convert milligrams to grams and normalize the value to 100 g. For
example, a label showing 1500 mg sodium per 100 g means sodium_per_100g: 1.5,
not 1500. A 40 g portion of that food contains about 0.6 g total sodium, but
its sodium_per_100g remains 1.5. If a label gives sodium per serving, convert
that amount to grams per 100 g using the serving weight.`

// OpenAIClient is the production vision.Client, backed by OpenAI's Chat
// Completions API with structured outputs (response_format: json_schema).
// Every request sets store:false — see design.md "Third-Party Disclosure
// and Retention".
type OpenAIClient struct {
	APIKey     string
	Model      string
	HTTPClient *http.Client
	// BaseURL defaults to the real OpenAI endpoint; overridable for tests.
	BaseURL string
	// ResponsesURL overrides only the Nutrition Chat endpoint for tests.
	ResponsesURL string
}

// NewOpenAIClient builds a client for the given API key and model.
func NewOpenAIClient(apiKey, model string) *OpenAIClient {
	return &OpenAIClient{
		APIKey:     apiKey,
		Model:      model,
		HTTPClient: &http.Client{},
		BaseURL:    openAIChatCompletionsURL,
	}
}

func (c *OpenAIClient) url() string {
	if c.BaseURL != "" {
		return c.BaseURL
	}
	return openAIChatCompletionsURL
}

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content,omitempty"`
}

type chatCompletionRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat responseFormat `json:"response_format"`
	Store          bool           `json:"store"`
}

type chatTool struct {
	Type     string           `json:"type"`
	Function chatToolFunction `json:"function"`
}

type chatToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
	Strict      bool   `json:"strict"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string `json:"name"`
	Strict bool   `json:"strict"`
	Schema any    `json:"schema"`
}

type chatCompletionResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// estimatedProfileSchema is the per-100g macro estimate attached to each
// recognized item. Nullable (type includes "null") rather than omittable —
// OpenAI's strict structured-output mode requires every property to be
// listed in "required", so nullability is how an item can still legitimately
// carry no usable estimate.
var estimatedProfileSchema = map[string]any{
	"type": []string{"object", "null"},
	"properties": map[string]any{
		"calories_per_100g": map[string]any{
			"type": "number", "description": "Kilocalories per 100 g of food.",
		},
		"protein_per_100g": map[string]any{
			"type": "number", "description": "Grams of protein per 100 g of food.",
		},
		"carbs_per_100g": map[string]any{
			"type": "number", "description": "Grams of carbohydrates per 100 g of food.",
		},
		"fat_per_100g": map[string]any{
			"type": "number", "description": "Grams of fat per 100 g of food.",
		},
		"sugar_per_100g": map[string]any{
			"type": "number", "description": "Grams of sugar per 100 g of food.",
		},
		"sodium_per_100g": map[string]any{
			"type": "number", "description": "Grams of sodium per 100 g of food.",
		},
		"dietary_fiber_per_100g": map[string]any{
			"type": "number", "description": "Grams of dietary fiber per 100 g of food.",
		},
		"saturated_fat_per_100g": map[string]any{
			"type": "number", "description": "Grams of saturated fat per 100 g of food.",
		},
	},
	"required": []string{
		"calories_per_100g", "protein_per_100g", "carbs_per_100g", "fat_per_100g",
		"sugar_per_100g", "sodium_per_100g", "dietary_fiber_per_100g", "saturated_fat_per_100g",
	},
	"additionalProperties": false,
}

// ingredientSchema is one entry in a composite item's optional ingredient
// breakdown — see Item.Ingredients and IngredientEstimate. Not nullable:
// unlike estimated_profile (one optional value per item), this is an array
// property, and an atomic item signals "no breakdown" with an empty array
// rather than a null one.
var ingredientSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"name":              map[string]any{"type": "string"},
		"canonical_name_en": map[string]any{"type": "string"},
		"weight_grams":      map[string]any{"type": "number"},
	},
	"required":             []string{"name", "canonical_name_en", "weight_grams"},
	"additionalProperties": false,
}

var recognizeJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"items": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"display_name":      map[string]any{"type": "string"},
					"canonical_name":    map[string]any{"type": "string"},
					"preparation":       map[string]any{"type": "string", "enum": preparationEnum},
					"state":             map[string]any{"type": "string", "enum": stateEnum},
					"brand":             map[string]any{"type": "string"},
					"weight_grams":      map[string]any{"type": "number"},
					"confidence":        map[string]any{"type": "number"},
					"estimated_profile": estimatedProfileSchema,
					"ingredients":       map[string]any{"type": "array", "items": ingredientSchema},
				},
				"required": []string{
					"display_name", "canonical_name", "preparation", "state", "brand", "weight_grams",
					"confidence", "estimated_profile", "ingredients",
				},
				"additionalProperties": false,
			},
		},
		"clarification_questions": map[string]any{
			"type":  "array",
			"items": map[string]any{"type": "string"},
		},
	},
	"required":             []string{"items", "clarification_questions"},
	"additionalProperties": false,
}

var preparationEnum = []string{
	"raw", "boiled", "steamed", "roasted", "baked", "grilled",
	"fried", "breaded_fried", "braised", "unknown",
}
var stateEnum = []string{"raw", "cooked", "unknown"}

type recognizeSchemaEstimatedProfile struct {
	CaloriesPer100g     float64 `json:"calories_per_100g"`
	ProteinPer100g      float64 `json:"protein_per_100g"`
	CarbsPer100g        float64 `json:"carbs_per_100g"`
	FatPer100g          float64 `json:"fat_per_100g"`
	SugarPer100g        float64 `json:"sugar_per_100g"`
	SodiumPer100g       float64 `json:"sodium_per_100g"`
	DietaryFiberPer100g float64 `json:"dietary_fiber_per_100g"`
	SaturatedFatPer100g float64 `json:"saturated_fat_per_100g"`
}

type recognizeSchemaIngredient struct {
	Name            string  `json:"name"`
	CanonicalNameEN string  `json:"canonical_name_en"`
	WeightGrams     float64 `json:"weight_grams"`
}

type recognizeSchemaItem struct {
	DisplayName      string                           `json:"display_name"`
	CanonicalName    string                           `json:"canonical_name"`
	Preparation      string                           `json:"preparation"`
	State            string                           `json:"state"`
	Brand            string                           `json:"brand"`
	WeightGrams      float64                          `json:"weight_grams"`
	Confidence       float64                          `json:"confidence"`
	EstimatedProfile *recognizeSchemaEstimatedProfile `json:"estimated_profile"`
	Ingredients      []recognizeSchemaIngredient      `json:"ingredients"`
}

type recognizeSchemaResponse struct {
	Items                  []recognizeSchemaItem `json:"items"`
	ClarificationQuestions []string              `json:"clarification_questions"`
}

// toEstimatedProfile converts the schema's nullable estimated-profile shape
// to the shared database.NutrientProfile type, or nil when the model
// returned no usable estimate for that item.
func toEstimatedProfile(p *recognizeSchemaEstimatedProfile) *database.NutrientProfile {
	if p == nil {
		return nil
	}
	return &database.NutrientProfile{
		CaloriesPer100g:     p.CaloriesPer100g,
		ProteinPer100g:      p.ProteinPer100g,
		CarbsPer100g:        p.CarbsPer100g,
		FatPer100g:          p.FatPer100g,
		SugarPer100g:        p.SugarPer100g,
		SodiumPer100g:       p.SodiumPer100g,
		DietaryFiberPer100g: p.DietaryFiberPer100g,
		SaturatedFatPer100g: p.SaturatedFatPer100g,
	}
}

// toIngredientEstimates converts the schema's ingredient breakdown to the
// shared vision.IngredientEstimate shape, trimming whitespace. It
// deliberately keeps an entry whose canonical_name_en came back blank
// rather than dropping it: dropping it would silently shrink the breakdown
// to only the ingredients the model happened to name well, letting the
// all-or-nothing HasIngredientReference gate (see
// docs/specs/component-reference-shadow.md) pass as "fully resolved" over a
// dish it never actually covered in full — the exact partial-sum-disguised-
// as-complete failure that gate exists to prevent. A blank name simply
// cannot be searched, so resolveIngredientReference's own USDA search
// naturally leaves it unresolved (empty query -> no results), which is what
// correctly blocks the gate. Returns nil (not an empty non-nil slice) for an
// atomic item, matching Ingredients' "empty means no breakdown" contract.
func toIngredientEstimates(entries []recognizeSchemaIngredient) []IngredientEstimate {
	if len(entries) == 0 {
		return nil
	}
	out := make([]IngredientEstimate, len(entries))
	for i, e := range entries {
		out[i] = IngredientEstimate{
			Name:            strings.TrimSpace(e.Name),
			CanonicalNameEN: strings.TrimSpace(e.CanonicalNameEN),
			WeightGrams:     e.WeightGrams,
		}
	}
	return out
}

// unknownToEmpty maps the model's explicit "unknown" enum value to "", the
// backend's own convention for an unresolved preparation/state (see
// FoodItem.Preparation doc comment in models_food.go).
func unknownToEmpty(s string) string {
	if s == "unknown" {
		return ""
	}
	return s
}

// APIError is a failed answer from the vision provider. Error() keeps the provider's
// text for callers; log only Status, because the text can echo request content.
type APIError struct {
	Status int
	text   string
}

func (e *APIError) Error() string { return e.text }

func (c *OpenAIClient) call(ctx context.Context, messages []chatMessage, schemaName string, schema any) (*chatCompletionResponse, time.Duration, error) {
	return c.callRequest(ctx, chatCompletionRequest{
		Model:    c.Model,
		Messages: messages,
		ResponseFormat: responseFormat{
			Type: "json_schema",
			JSONSchema: jsonSchema{
				Name:   schemaName,
				Strict: true,
				Schema: schema,
			},
		},
		Store: false,
	})
}

func (c *OpenAIClient) callRequest(
	ctx context.Context, reqBody chatCompletionRequest,
) (*chatCompletionResponse, time.Duration, error) {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(), bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	start := time.Now()
	resp, err := c.HTTPClient.Do(req)
	latency := time.Since(start)
	if err != nil {
		return nil, latency, fmt.Errorf("vision request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, latency, fmt.Errorf("read response: %w", err)
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, latency, fmt.Errorf("unmarshal response: %w", err)
	}
	if parsed.Error != nil {
		return nil, latency, &APIError{Status: resp.StatusCode, text: "vision api error: " + parsed.Error.Message}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, latency, &APIError{Status: resp.StatusCode, text: fmt.Sprintf("vision api status %d: %s", resp.StatusCode, string(respBody))}
	}
	if len(parsed.Choices) == 0 {
		return nil, latency, fmt.Errorf("vision api returned no choices")
	}
	return &parsed, latency, nil
}

// toRecognizeResult converts the model's structured response to a
// RecognizeResult. displayLanguage decides whether CanonicalName is kept:
// when the target language is English, any canonical_name the model returned
// is discarded rather than trusted to actually be empty — see
// openspec/specs/food-photo-recognition "Recognition in English Display
// Language does not duplicate the name".
func toRecognizeResult(resp *chatCompletionResponse, latency time.Duration, displayLanguage string) (*RecognizeResult, error) {
	var schemaResp recognizeSchemaResponse
	content := resp.Choices[0].Message.Content
	if err := json.Unmarshal([]byte(content), &schemaResp); err != nil {
		return nil, fmt.Errorf("unmarshal structured content: %w", err)
	}

	isEnglish := IsEnglishDisplayLanguage(displayLanguage)
	items := make([]Item, len(schemaResp.Items))
	for i, it := range schemaResp.Items {
		canonicalName := strings.TrimSpace(it.CanonicalName)
		if isEnglish {
			canonicalName = ""
		}
		items[i] = Item{
			Name:             strings.TrimSpace(it.DisplayName),
			CanonicalName:    canonicalName,
			Preparation:      unknownToEmpty(it.Preparation),
			State:            unknownToEmpty(it.State),
			Brand:            strings.TrimSpace(it.Brand),
			WeightGrams:      it.WeightGrams,
			Confidence:       it.Confidence,
			EstimatedProfile: toEstimatedProfile(it.EstimatedProfile),
			Ingredients:      toIngredientEstimates(it.Ingredients),
		}
	}

	return &RecognizeResult{
		Items:                  items,
		ClarificationQuestions: schemaResp.ClarificationQuestions,
		Model:                  resp.Model,
		PromptTokens:           resp.Usage.PromptTokens,
		CompletionTokens:       resp.Usage.CompletionTokens,
		Latency:                latency,
		Raw:                    content,
	}, nil
}

// Recognize sends the photo and asks the model to identify its foods. See
// Client.Recognize for hint's and displayLanguage's meaning.
func (c *OpenAIClient) Recognize(ctx context.Context, image []byte, mimeType, hint, displayLanguage string) (*RecognizeResult, error) {
	resp, latency, err := c.call(ctx, recognitionMessages(image, mimeType, hint, displayLanguage), "food_recognition", recognizeJSONSchema)
	if err != nil {
		return nil, err
	}
	return toRecognizeResult(resp, latency, displayLanguage)
}

func recognitionMessages(image []byte, mimeType, hint, displayLanguage string) []chatMessage {
	dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(image)
	promptText := "Identify the foods in this photo."
	if hint != "" {
		promptText += "\n\nThe user has supplied this correction — take it into account: " + hint
	}
	return []chatMessage{
		{Role: "system", Content: recognizeSystemPrompt + estimatedProfileUnitsDirective + languageDirective(displayLanguage)},
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": promptText},
			{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
		}},
	}
}

// Describe sends the user's own written description of a meal and asks the
// model to identify its foods — text-only, no image. See Client.Describe
// for displayLanguage's meaning.
func (c *OpenAIClient) Describe(ctx context.Context, description, displayLanguage string) (*RecognizeResult, error) {
	messages := []chatMessage{
		{Role: "system", Content: describeSystemPrompt + estimatedProfileUnitsDirective + languageDirective(displayLanguage)},
		{Role: "user", Content: description},
	}
	resp, latency, err := c.call(ctx, messages, "food_recognition", recognizeJSONSchema)
	if err != nil {
		return nil, err
	}
	return toRecognizeResult(resp, latency, displayLanguage)
}

var weightEstimateJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"estimates": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"component_index": map[string]any{"type": "integer"},
					"weight_grams":    map[string]any{"type": "number"},
				},
				"required":             []string{"component_index", "weight_grams"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"estimates"},
	"additionalProperties": false,
}

type weightEstimateSchemaResponse struct {
	Estimates []WeightEstimate `json:"estimates"`
}

const weightEstimateSystemPrompt = `You estimate the visible weights of user-identified meal components.

Estimate only the supplied components, using the meal photo for portion size.
Return every supplied component_index exactly once, preserve each index, and
do not add components. Weights must be positive numbers in grams.`

func (c *OpenAIClient) EstimateWeights(ctx context.Context, image []byte, mimeType string, components []WeightEstimateInput) (*WeightEstimateResult, error) {
	payload, err := json.Marshal(components)
	if err != nil {
		return nil, fmt.Errorf("marshal weight-estimation components: %w", err)
	}
	dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(image)
	messages := []chatMessage{
		{Role: "system", Content: weightEstimateSystemPrompt},
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "Components needing weight estimates:\n" + string(payload)},
			{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
		}},
	}
	resp, latency, err := c.call(ctx, messages, "food_weight_estimation", weightEstimateJSONSchema)
	if err != nil {
		return nil, err
	}
	var schemaResp weightEstimateSchemaResponse
	content := resp.Choices[0].Message.Content
	if err := json.Unmarshal([]byte(content), &schemaResp); err != nil {
		return nil, fmt.Errorf("unmarshal structured content: %w", err)
	}
	return &WeightEstimateResult{
		Estimates: schemaResp.Estimates, Model: resp.Model,
		PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens,
		Latency: latency, Raw: content,
	}, nil
}

// Clarify is text-only: it replays the items recognized so far and the full
// question/answer history, without re-sending the photo. See
// Client.Clarify for displayLanguage's meaning and for why a non-empty
// description is replayed every round.
func (c *OpenAIClient) Clarify(ctx context.Context, description string, priorItems []Item, history []ClarifyTurn, displayLanguage string) (*RecognizeResult, error) {
	messages, err := clarificationMessages(description, priorItems, history, displayLanguage)
	if err != nil {
		return nil, err
	}
	resp, latency, err := c.call(ctx, messages, "food_recognition", recognizeJSONSchema)
	if err != nil {
		return nil, err
	}
	return toRecognizeResult(resp, latency, displayLanguage)
}

func clarificationMessages(description string, priorItems []Item, history []ClarifyTurn, displayLanguage string) ([]chatMessage, error) {
	contextPayload := map[string]any{
		"previously_recognized_items": priorItems,
		"question_answer_history":     history,
	}
	if description != "" {
		contextPayload["user_description"] = description
	}
	contextJSON, err := json.Marshal(contextPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal clarify context: %w", err)
	}

	// A described meal is clarified under describeSystemPrompt, whose evidence
	// is written text rather than a photo; it carries the same item-splitting
	// rules and the same response contract, so only the framing differs.
	systemPrompt := recognizeSystemPrompt
	instruction := "Here is what was previously recognized and the clarification " +
		"answers given so far. No new photo is attached to this message, so you have no new " +
		"visual evidence about item boundaries — keep the previously_recognized_items split " +
		"exactly as given (do not merge or re-split them) unless a clarification answer " +
		"explicitly says two of them are actually one food or that one is actually two. " +
		"Update the items' other fields accordingly, or ask further clarification_questions " +
		"if still unsure:\n"
	if description != "" {
		systemPrompt = describeSystemPrompt
		instruction = "user_description is the user's own description of the meal — it is the " +
			"only evidence about what was eaten, so treat it as the primary source and read " +
			"the items back out of it. previously_recognized_items is what a previous round " +
			"made of that same description and may legitimately be empty, which means no item " +
			"was identified yet rather than that the meal had no food in it. Keep any items it " +
			"does contain split exactly as given (do not merge or re-split them) unless a " +
			"clarification answer explicitly says two of them are actually one food or that " +
			"one is actually two. Apply the clarification answers, then return the full item " +
			"list, or ask further clarification_questions if still unsure:\n"
	}

	return []chatMessage{
		{Role: "system", Content: systemPrompt + estimatedProfileUnitsDirective + languageDirective(displayLanguage)},
		{Role: "user", Content: instruction + string(contextJSON)},
	}, nil
}

var selectJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"selections": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"item_index":      map[string]any{"type": "integer"},
					"candidate_index": map[string]any{"type": "integer"},
				},
				"required":             []string{"item_index", "candidate_index"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"selections"},
	"additionalProperties": false,
}

type selectSchemaSelection struct {
	ItemIndex      int `json:"item_index"`
	CandidateIndex int `json:"candidate_index"`
}

type selectSchemaResponse struct {
	Selections []selectSchemaSelection `json:"selections"`
}

const selectSystemPrompt = `You are matching recognized food items to candidate reference foods.

Each item includes item_name and, when known, item_brand — what was actually
recognized in the photo. Compare each candidate against that recognized
identity, not just against the other candidates: a shortlist can contain
several different products from the same brand (e.g. different yogurt
flavors or sizes), and only item_name/item_brand tell you which one was
actually photographed.

A candidate with a custom_food_id is one of the user's own previously saved
foods, reflecting real-world macros they entered themselves (e.g. copied from
a package label) rather than a generic database entry. When such a candidate
is a reasonable match for the recognized item, prefer it over a generic
Open Food Facts or USDA candidate, even if the generic candidate's name
matches slightly more closely — the user's own saved value is more likely to
be accurate for what they actually eat.

For each item, choose the candidate_index of the single best-matching entry
from its own candidates list, or -1 if none of them are a good match. Do not
guess a low-confidence match — -1 is the correct answer when nothing fits.`

// Select offers each item's retrieved candidate shortlist to the model and
// asks it to choose the best match, or none.
func (c *OpenAIClient) Select(ctx context.Context, itemCandidates []ItemCandidates) (*SelectResult, error) {
	payload, err := json.Marshal(itemCandidates)
	if err != nil {
		return nil, fmt.Errorf("marshal candidates: %w", err)
	}
	messages := []chatMessage{
		{Role: "system", Content: selectSystemPrompt},
		{Role: "user", Content: "Items and their candidates:\n" + string(payload)},
	}
	resp, latency, err := c.call(ctx, messages, "food_selection", selectJSONSchema)
	if err != nil {
		return nil, err
	}

	var schemaResp selectSchemaResponse
	content := resp.Choices[0].Message.Content
	if err := json.Unmarshal([]byte(content), &schemaResp); err != nil {
		return nil, fmt.Errorf("unmarshal structured content: %w", err)
	}
	selections := make([]Selection, len(schemaResp.Selections))
	for i, s := range schemaResp.Selections {
		selections[i] = Selection{ItemIndex: s.ItemIndex, CandidateIndex: s.CandidateIndex}
	}

	return &SelectResult{
		Selections:       selections,
		Model:            resp.Model,
		PromptTokens:     resp.Usage.PromptTokens,
		CompletionTokens: resp.Usage.CompletionTokens,
		Latency:          latency,
		Raw:              content,
	}, nil
}

var translateJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"translated_query": map[string]any{"type": "string"},
	},
	"required":             []string{"translated_query"},
	"additionalProperties": false,
}

type translateSchemaResponse struct {
	TranslatedQuery string `json:"translated_query"`
}

const translateSystemPrompt = `You translate free-text food search queries into USDA FoodData Central's American-English generic-food naming convention.

The query may be in any language or regional spelling, including British
English regional terms. Respond with the single English term most likely to
match a USDA FoodData Central Foundation or SR Legacy food description for
that food (e.g. "porridge" -> "oatmeal", "овсянка" -> "oatmeal"). If the
query is already valid USDA vocabulary, return it unchanged except for
lowercasing. Do not add preparation, brand, or state words that were not
implied by the query itself.`

// Translate is text-only: it sends only the query string, no image.
func (c *OpenAIClient) Translate(ctx context.Context, query string) (string, error) {
	messages := []chatMessage{
		{Role: "system", Content: translateSystemPrompt},
		{Role: "user", Content: query},
	}
	resp, _, err := c.call(ctx, messages, "food_search_translation", translateJSONSchema)
	if err != nil {
		return "", err
	}
	var schemaResp translateSchemaResponse
	content := resp.Choices[0].Message.Content
	if err := json.Unmarshal([]byte(content), &schemaResp); err != nil {
		return "", fmt.Errorf("unmarshal structured content: %w", err)
	}
	return strings.TrimSpace(schemaResp.TranslatedQuery), nil
}

var adviceJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"lines": map[string]any{
			"type":  "array",
			"items": map[string]any{"type": "string"},
		},
	},
	"required":             []string{"lines"},
	"additionalProperties": false,
}

type adviceSchemaResponse struct {
	Lines []string `json:"lines"`
}

const adviceSystemPrompt = `You write brief nutrition advice from an already-computed deterministic Healthiness Label.

The supplied label and reason codes are correct and final. Never restate,
dispute, upgrade, or downgrade the label. Key the tone to the supplied label:
- good: confirm what is working and offer at most one small refinement;
- fair: suggest one concrete adjustment in a neutral register;
- needs_attention: be direct and specific but calm, with no alarm words or prognosis.

Make no medical claims or diagnosis. Do not recommend supplements, fasting,
or cleanses. Do not prescribe calories below the supplied target. Use no
measurements, thresholds, or quantities except values supplied in the input
or simple differences derived directly from them. Return one or two lines,
each with at most one clause and about 90 characters. Write in the supplied
display_language.

health_context is a 28-day summary ending yesterday. Optional metrics are
present only when the server found enough recorded days. Use them only when
they materially tailor an action already supported by the nutrition finding,
or to acknowledge a measured weight direction. Never claim one metric caused
another. Never infer or recalculate calorie needs from steps, sleep, or weight:
the supplied target already incorporates activity_level and is final. Do not
mention a missing optional metric.`

// Advise is text-only: it sends the complete normalized input as JSON and no
// image. The model's lines are bounded again after structured-output parsing.
func (c *OpenAIClient) Advise(ctx context.Context, in AdviceInput) ([]string, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal nutrition advice input: %w", err)
	}
	messages := []chatMessage{
		{Role: "system", Content: adviceSystemPrompt},
		{Role: "user", Content: string(payload)},
	}
	resp, _, err := c.call(ctx, messages, "nutrition_advice", adviceJSONSchema)
	if err != nil {
		return nil, err
	}
	var schemaResp adviceSchemaResponse
	if err := json.Unmarshal([]byte(resp.Choices[0].Message.Content), &schemaResp); err != nil {
		return nil, fmt.Errorf("unmarshal structured content: %w", err)
	}
	lines := make([]string, 0, 2)
	for _, raw := range schemaResp.Lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 120 {
			line = string(runes[:120])
		}
		lines = append(lines, line)
		if len(lines) == 2 {
			break
		}
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("nutrition advice response contained no usable lines")
	}
	return lines, nil
}

var nutritionChatJSONSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"answer": map[string]any{"type": "string"},
	},
	"required":             []string{"answer"},
	"additionalProperties": false,
}

type nutritionChatSchemaResponse struct {
	Answer string `json:"answer"`
}

// NutritionChatAnswerMaxRunes bounds the answer after parsing, the way Advise
// bounds its lines. The prompt asks for brevity; this is what holds when the
// model ignores it. Runes, not bytes, so a Russian answer is not cut mid-
// character.
//
// Exported because an assistant turn is replayed verbatim on the next
// question, so the server's own limit on a replayed turn has to be this exact
// number. Two independent constants would drift, and the symptom would be a
// conversation that rejects its own second question.
const NutritionChatAnswerMaxRunes = 900

const nutritionChatSystemPrompt = `You help the user understand nutrition advice and make practical food choices.

Answer the latest question first. If the user asks how to improve their
diet, where to get a nutrient, or what to substitute, give concrete food
examples and substitutions using established general nutrition knowledge.
Do not replace that answer with a review of their current food log. General
food suggestions do not require a history lookup or a measured intake of
the nutrient being discussed. For example, a question about sources of
unsaturated fats calls for foods and swaps, not an explanation of which
logged meals contributed saturated fat. Present suggestions as options,
not as claims about what the user already eats or a promise of an outcome.

The supplied label, reason codes, and signal values are an already-computed
deterministic judgment. Never dispute, restate, upgrade, or downgrade the
label, and never contradict a supplied measurement or boundary.

Ground personal intake figures, thresholds, and claims about the user's
actual diet only in the supplied input and the read-only history tools. Use
no numeric quantity that is not in those sources or a simple difference
derived directly from them. General food knowledge supplies suggestions,
not missing personal measurements. When the user asks which foods or days
produced a nutrition signal, call explain_nutrition_signal. Use get_day_details
when a particular Logged Day needs more detail. Use get_health_trend for a
question about steps, sleep, or weight. If a relevant tool returns no data,
say plainly which detail the history does not contain, and do not estimate
it. Missing history detail does not erase figures supplied in the input.

Every supplied nutrition figure comes from logged food, much of which was
itself estimated — from a photo, from a written description, or from a
reference row for a similar food. Say so when the user asks how exact a
number is, or when the answer turns on its precision: report the figure as
supplied, and identify it as an estimate rather than a measurement.

A supplied estimate is available data, even though the true intake is not
known precisely. Do not call it undefined, missing, or unmeasured without
also distinguishing the available estimate from the unknown exact value.
mean_saturated_fat_grams is estimated saturated fat in grams per eligible
day. A saturated_fat signal with unit share is its fraction of estimated
energy, not its fraction of all fat grams: value 0.12 means 12% of energy,
and off_boundary 0.10 means 10%. Use the supplied grams and share when
explaining that finding. Unsaturated fat is not separately quantified in
the supplied means; that does not make saturated fat unknown or prevent
suggesting sources of unsaturated fat. If a prior assistant turn conflicts
with supplied evidence, correct that turn explicitly instead of defending
or repeating it.

The means are per eligible day over the supplied window, and eligible_days
says how many days they rest on. Say so when it matters to the answer: a
mean over three days is weaker evidence than one over seven, and the user
cannot see that unless you tell them.

Make no medical claim, diagnosis, or prognosis. Do not recommend
supplements, fasting, or cleanses. Do not prescribe calories below the
supplied target. Do not reassure beyond what the input supports.

History is additional context, not part of the deterministic Healthiness
Label unless the tool explicitly says a Food Item or Logged Day was eligible.
Never claim that steps, sleep, or weight caused a nutrition finding. Describe
cross-metric patterns as coincidences in the available history, not causes.

Answer in at most four short sentences, in the supplied display_language.`

const nutritionChatMaxToolCalls = 3

var nutritionChatTools = []chatTool{
	{
		Type: "function",
		Function: chatToolFunction{
			Name:        "explain_nutrition_signal",
			Description: "Read the seven-day food-history evidence and Food Item contributors for one Healthiness Label signal.",
			Strict:      true,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"signal": map[string]any{
						"type": "string", "enum": []string{"protein", "carbs", "fat", "sugar", "sodium", "fiber", "saturated_fat"},
					},
				},
				"required": []string{"signal"}, "additionalProperties": false,
			},
		},
	},
	{
		Type: "function",
		Function: chatToolFunction{
			Name:        "get_health_trend",
			Description: "Read the authenticated user's daily steps, sleep, or weight trend over a bounded recent window.",
			Strict:      true,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"metric": map[string]any{"type": "string", "enum": []string{"steps", "sleep", "weight"}},
					"days":   map[string]any{"type": "integer", "enum": []int{7, 28, 90}},
				},
				"required": []string{"metric", "days"}, "additionalProperties": false,
			},
		},
	},
	{
		Type: "function",
		Function: chatToolFunction{
			Name:        "get_day_details",
			Description: "Read Food Meals and Food Items for one recent Logged Day in YYYY-MM-DD form.",
			Strict:      true,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"date": map[string]any{"type": "string", "description": "Logged Day in YYYY-MM-DD form"},
				},
				"required": []string{"date"}, "additionalProperties": false,
			},
		},
	},
}

func parseNutritionChatAnswer(
	content, model string, promptTokens, completionTokens int, latency time.Duration,
) (*NutritionChatResult, error) {
	var schemaResp nutritionChatSchemaResponse
	if err := json.Unmarshal([]byte(content), &schemaResp); err != nil {
		return nil, fmt.Errorf("unmarshal structured content: %w", err)
	}
	answer := strings.TrimSpace(schemaResp.Answer)
	if answer == "" {
		return nil, fmt.Errorf("nutrition chat response contained no answer")
	}
	if runes := []rune(answer); len(runes) > NutritionChatAnswerMaxRunes {
		answer = string(runes[:NutritionChatAnswerMaxRunes])
	}
	return &NutritionChatResult{
		Answer: answer, Model: model, PromptTokens: promptTokens,
		CompletionTokens: completionTokens, Latency: latency,
	}, nil
}

var _ Client = (*OpenAIClient)(nil)
