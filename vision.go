package main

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
)

type BottleEstimate struct {
	SKUCode         string  `json:"sku_code"`
	DetectedName    string  `json:"detected_name"`
	Brand           string  `json:"brand"`
	Category        string  `json:"category"`
	SizeML          int     `json:"size_ml"`
	FillTenths      float64 `json:"fill_tenths"`
	Confidence      string  `json:"confidence"`
	IsOpaque        bool    `json:"is_opaque"`
	VisualCue       string  `json:"visual_cue"`
	NeedsSingleShot bool    `json:"needs_single_shot"`
	PositionIndex   int     `json:"position_index"`
}

type VisionEstimator interface {
	Enabled() bool
	ModelName() string
	EstimateSingle(ctx context.Context, img []byte, mimeType string, catalog []SKU) (*BottleEstimate, string, error)
	EstimateShelf(ctx context.Context, img []byte, mimeType string, catalog []SKU) ([]BottleEstimate, string, error)
}

type GeminiEstimator struct {
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

func newGeminiEstimator(apiKey, model, baseURL string) *GeminiEstimator {
	if model == "" {
		model = defaultGeminiModel
	}
	if baseURL == "" {
		baseURL = defaultGeminiBaseURL
	}
	return &GeminiEstimator{
		apiKey:  strings.TrimSpace(apiKey),
		model:   strings.TrimSpace(model),
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: 45 * time.Second},
	}
}

func (g *GeminiEstimator) Enabled() bool {
	return g.apiKey != ""
}

func (g *GeminiEstimator) ModelName() string {
	return g.model
}

func (g *GeminiEstimator) EstimateSingle(ctx context.Context, img []byte, mimeType string, catalog []SKU) (*BottleEstimate, string, error) {
	prompt := buildSinglePrompt(catalog)
	schema := singleBottleSchema()

	rawJSON, err := g.generate(ctx, img, mimeType, prompt, schema)
	if err != nil {
		return nil, "", err
	}

	var est BottleEstimate
	if err := json.Unmarshal([]byte(rawJSON), &est); err != nil {
		return nil, rawJSON, fmt.Errorf("parse single estimate json: %w", err)
	}
	est.FillTenths = snapToTenths(est.FillTenths)
	est.Confidence = normalizeConfidence(est.Confidence)
	est.PositionIndex = 1
	if est.SizeML <= 0 {
		est.SizeML = 750
	}
	if est.IsOpaque {
		est.Confidence = "low"
		est.NeedsSingleShot = false
	}
	return &est, rawJSON, nil
}

func (g *GeminiEstimator) EstimateShelf(ctx context.Context, img []byte, mimeType string, catalog []SKU) ([]BottleEstimate, string, error) {
	prompt := buildShelfPrompt(catalog)
	schema := shelfSchema()

	rawJSON, err := g.generate(ctx, img, mimeType, prompt, schema)
	if err != nil {
		return nil, "", err
	}

	var wrapper struct {
		Bottles []BottleEstimate `json:"bottles"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &wrapper); err != nil {
		return nil, rawJSON, fmt.Errorf("parse shelf estimate json: %w", err)
	}

	for i := range wrapper.Bottles {
		b := &wrapper.Bottles[i]
		b.FillTenths = snapToTenths(b.FillTenths)
		b.Confidence = normalizeConfidence(b.Confidence)
		if b.PositionIndex <= 0 {
			b.PositionIndex = i + 1
		}
		if b.SizeML <= 0 {
			b.SizeML = 750
		}
		if b.IsOpaque {
			b.Confidence = "low"
			b.NeedsSingleShot = true
		}
	}
	return wrapper.Bottles, rawJSON, nil
}

type geminiRequest struct {
	Contents         []geminiContent `json:"contents"`
	GenerationConfig geminiGenConfig `json:"generationConfig"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inline_data,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

type geminiGenConfig struct {
	Temperature      float64        `json:"temperature"`
	ResponseMimeType string         `json:"responseMimeType"`
	ResponseSchema   map[string]any `json:"responseSchema"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

func (g *GeminiEstimator) generate(ctx context.Context, img []byte, mimeType, prompt string, schema map[string]any) (string, error) {
	if !g.Enabled() {
		return "", fmt.Errorf("GEMINI_API_KEY is not configured")
	}
	if mimeType == "" {
		mimeType = "image/jpeg"
	}

	reqBody := geminiRequest{
		Contents: []geminiContent{
			{
				Parts: []geminiPart{
					{
						InlineData: &geminiInlineData{
							MimeType: mimeType,
							Data:     base64.StdEncoding.EncodeToString(img),
						},
					},
					{Text: prompt},
				},
			},
		},
		GenerationConfig: geminiGenConfig{
			Temperature:      0.1,
			ResponseMimeType: "application/json",
			ResponseSchema:   schema,
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal gemini request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", g.baseURL, g.model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.apiKey)

	resp, err := g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gemini request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read gemini response: %w", err)
	}

	var parsed geminiResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		if resp.StatusCode >= 400 {
			return "", fmt.Errorf("gemini API error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return "", fmt.Errorf("decode gemini response: %w", err)
	}

	if parsed.Error != nil {
		return "", fmt.Errorf("gemini API error (%d %s): %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("gemini API error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("gemini returned no content")
	}

	text := strings.TrimSpace(parsed.Candidates[0].Content.Parts[0].Text)
	if text == "" {
		return "", fmt.Errorf("gemini returned empty text (finishReason=%s)", parsed.Candidates[0].FinishReason)
	}
	return text, nil
}

func bottlePropertiesSchema() map[string]any {
	return map[string]any{
		"sku_code": map[string]any{
			"type":        "STRING",
			"description": "Exact sku_code from the provided catalog if matched, otherwise empty string.",
		},
		"detected_name": map[string]any{
			"type":        "STRING",
			"description": "Full spirit expression name read from the label (include distillery and expression).",
		},
		"brand": map[string]any{
			"type":        "STRING",
			"description": "Brand or distillery name.",
		},
		"category": map[string]any{
			"type":        "STRING",
			"description": "Spirit category (e.g., Bourbon, Rye, Scotch, Irish Whiskey, Gin, Vodka, Tequila, Mezcal, Rum, Amaro, Liqueur).",
		},
		"size_ml": map[string]any{
			"type":        "INTEGER",
			"description": "Estimated bottle size in milliliters (e.g., 750, 700, 1000, 1750).",
		},
		"fill_tenths": map[string]any{
			"type":        "NUMBER",
			"description": "Estimated remaining liquid volume out of 1.0, rounded to the nearest 0.1 tenth (0.0 empty through 1.0 sealed/full).",
		},
		"confidence": map[string]any{
			"type":        "STRING",
			"enum":        []string{"high", "medium", "low"},
			"description": "Confidence in the fill level estimate: high, medium, or low.",
		},
		"is_opaque": map[string]any{
			"type":        "BOOLEAN",
			"description": "True if the bottle is ceramic, painted, foil-wrapped, or too dark to see the liquid level.",
		},
		"visual_cue": map[string]any{
			"type":        "STRING",
			"description": "Short description of where the liquid meniscus sits (e.g., 'just below shoulder', 'midway through front label', 'opaque ceramic bottle').",
		},
		"needs_single_shot": map[string]any{
			"type":        "BOOLEAN",
			"description": "True if the bottle is occluded, blurry, angled, opaque, or a clear spirit whose level is uncertain and should be retaken individually.",
		},
		"position_index": map[string]any{
			"type":        "INTEGER",
			"description": "1-based left-to-right position in the photo.",
		},
	}
}

func bottleRequiredFields() []string {
	return []string{
		"sku_code", "detected_name", "brand", "category", "size_ml",
		"fill_tenths", "confidence", "is_opaque", "visual_cue",
		"needs_single_shot", "position_index",
	}
}

func singleBottleSchema() map[string]any {
	return map[string]any{
		"type":       "OBJECT",
		"properties": bottlePropertiesSchema(),
		"required":   bottleRequiredFields(),
	}
}

func shelfSchema() map[string]any {
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"bottles": map[string]any{
				"type":        "ARRAY",
				"description": "All visible spirit bottles ordered left-to-right.",
				"items": map[string]any{
					"type":       "OBJECT",
					"properties": bottlePropertiesSchema(),
					"required":   bottleRequiredFields(),
				},
			},
		},
		"required": []string{"bottles"},
	}
}

func formatCatalogContext(catalog []SKU) string {
	if len(catalog) == 0 {
		return "Catalog is currently empty. Set sku_code to \"\" and populate detected_name, brand, category, and size_ml from the label."
	}
	var b strings.Builder
	b.WriteString("Known SKU Catalog (match sku_code ONLY if the bottle clearly matches one of these entries):\n")
	for _, s := range catalog {
		fmt.Fprintf(&b, "- sku_code=%q | name=%q | size_ml=%d", s.SKUCode, s.Name, s.SizeML)
		if s.Brand != "" {
			fmt.Fprintf(&b, " | brand=%q", s.Brand)
		}
		if s.Category != "" {
			fmt.Fprintf(&b, " | category=%q", s.Category)
		}
		if s.IsOpaque {
			b.WriteString(" | opaque=true")
		}
		if s.GeometryNotes != "" {
			fmt.Fprintf(&b, " | geometry=%q", s.GeometryNotes)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func buildSinglePrompt(catalog []SKU) string {
	return fmt.Sprintf(`You are an experienced bar manager performing spirit inventory ("tenthing").
Analyze the single primary bottle in this photo and return structured JSON.

%s

Instructions:
1. Identify the bottle from the label and match it to an exact sku_code from the catalog when possible; otherwise set sku_code to "".
2. Estimate remaining liquid VOLUME (not raw pixel height!) out of 1.0, rounded to the nearest 0.1 tenth (0.0, 0.1, ..., 1.0).
   - Account for bottle geometry: thick glass bases/punts displace space at the bottom, and tapered shoulders/necks hold much less volume per inch than the main cylinder.
   - Use 1.0 for an unopened/sealed bottle or liquid at the normal fill line in the neck.
   - Use 0.0 only if completely empty.
3. For ceramic, painted, foil-wrapped, or very dark opaque bottles where the meniscus cannot be seen: set is_opaque=true, confidence="low", fill_tenths=0.5 (placeholder), and explain in visual_cue that the level cannot be seen.
4. For clear spirits (vodka, gin, blanco tequila, white rum) against busy backgrounds where the meniscus is hard to distinguish, set confidence="low" and note the uncertainty in visual_cue.
5. Keep visual_cue concise (under 15 words), anchored to physical bottle landmarks (e.g., "liquid at bottom of shoulder", "just above top edge of front label").
6. Set position_index=1 and needs_single_shot=false.`, formatCatalogContext(catalog))
}

func buildShelfPrompt(catalog []SKU) string {
	return fmt.Sprintf(`You are an experienced bar manager performing spirit inventory ("tenthing") on a shelf photo containing multiple bottles.
Identify EVERY visible spirit bottle in the foreground row, ordered strictly left-to-right (position_index 1, 2, 3, ...).

%s

Instructions:
1. For each bottle, match sku_code to the catalog when clearly identifiable; otherwise set sku_code to "".
2. Estimate remaining liquid VOLUME (not raw height!) out of 1.0, rounded to the nearest 0.1 tenth. Account for glass punts, curved shoulders, and tapered necks.
3. Set needs_single_shot=true whenever a bottle is:
   - Partially occluded by another bottle or barware
   - Blurry, far away, or heavily angled so the label or meniscus is uncertain
   - Opaque/ceramic/dark glass where the liquid cannot be seen (also set is_opaque=true and confidence="low")
   - A clear spirit with low contrast against the background (also set confidence="low")
4. Keep visual_cue concise (under 15 words) explaining the meniscus position or why a retake is recommended.
5. Ignore glasses, shakers, and decorative props; include only spirit bottles.`, formatCatalogContext(catalog))
}

// matchCatalogSKU resolves an AI estimate against the known SKU catalog:
// exact case-insensitive sku_code -> exact case-insensitive name -> unique substring match.
func matchCatalogSKU(est BottleEstimate, catalog []SKU) *SKU {
	if len(catalog) == 0 {
		return nil
	}
	code := strings.ToLower(strings.TrimSpace(est.SKUCode))
	if code != "" {
		for i := range catalog {
			if strings.ToLower(strings.TrimSpace(catalog[i].SKUCode)) == code {
				return &catalog[i]
			}
		}
	}

	name := strings.ToLower(strings.TrimSpace(est.DetectedName))
	if name == "" {
		return nil
	}
	for i := range catalog {
		if strings.ToLower(strings.TrimSpace(catalog[i].Name)) == name {
			return &catalog[i]
		}
	}

	var match *SKU
	matches := 0
	for i := range catalog {
		cn := strings.ToLower(strings.TrimSpace(catalog[i].Name))
		if cn != "" && (strings.Contains(cn, name) || strings.Contains(name, cn)) {
			match = &catalog[i]
			matches++
		}
	}
	if matches == 1 {
		return match
	}
	return nil
}
