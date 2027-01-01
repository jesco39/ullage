package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSnapToTenths(t *testing.T) {
	cases := []struct {
		in, want float64
	}{
		{-0.3, 0.0},
		{0.0, 0.0},
		{0.04, 0.0},
		{0.05, 0.1},
		{0.56, 0.6},
		{0.94, 0.9},
		{1.2, 1.0},
	}
	for _, tc := range cases {
		if got := snapToTenths(tc.in); got != tc.want {
			t.Errorf("snapToTenths(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestMatchCatalogSKU(t *testing.T) {
	catalog := []SKU{
		{ID: 1, SKUCode: "BRB-WT101", Name: "Wild Turkey 101 Bourbon"},
		{ID: 2, SKUCode: "BRB-WTRB", Name: "Wild Turkey Rare Breed"},
		{ID: 3, SKUCode: "GIN-TANQ", Name: "Tanqueray London Dry Gin"},
	}

	if m := matchCatalogSKU(BottleEstimate{SKUCode: "brb-wt101"}, catalog); m == nil || m.ID != 1 {
		t.Fatalf("expected code match ID 1, got %+v", m)
	}
	if m := matchCatalogSKU(BottleEstimate{DetectedName: "Tanqueray London Dry Gin"}, catalog); m == nil || m.ID != 3 {
		t.Fatalf("expected exact name match ID 3, got %+v", m)
	}
	if m := matchCatalogSKU(BottleEstimate{DetectedName: "Tanqueray"}, catalog); m == nil || m.ID != 3 {
		t.Fatalf("expected unique substring match ID 3, got %+v", m)
	}
	if m := matchCatalogSKU(BottleEstimate{DetectedName: "Wild Turkey"}, catalog); m != nil {
		t.Fatalf("expected ambiguous substring match to return nil, got %+v", m)
	}
}

func TestGeminiEstimatorSingleAndShelf(t *testing.T) {
	var lastReq geminiRequest
	var lastKey string
	var lastPath string
	var modeToReturn string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastKey = r.Header.Get("x-goog-api-key")
		lastPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&lastReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		var text string
		if modeToReturn == "shelf" {
			text = `{"bottles":[{"sku_code":"BRB-WT101","detected_name":"Wild Turkey 101","brand":"Wild Turkey","category":"Bourbon","size_ml":750,"fill_tenths":0.74,"confidence":"high","is_opaque":false,"visual_cue":"below shoulder","needs_single_shot":false,"position_index":1},{"sku_code":"","detected_name":"Clase Azul","brand":"Clase Azul","category":"Tequila","size_ml":750,"fill_tenths":0.5,"confidence":"medium","is_opaque":true,"visual_cue":"opaque ceramic","needs_single_shot":false,"position_index":2}]}`
		} else if modeToReturn == "error" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"code":401,"status":"UNAUTHENTICATED","message":"bad key"}}`))
			return
		} else {
			text = `{"sku_code":"BRB-WT101","detected_name":"Wild Turkey 101","brand":"Wild Turkey","category":"Bourbon","size_ml":750,"fill_tenths":0.64,"confidence":"high","is_opaque":false,"visual_cue":"just above top of label","needs_single_shot":false,"position_index":1}`
		}
		resp := map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{{"text": text}}}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	est := newGeminiEstimator("test-secret-key", "gemini-3.5-flash-lite", srv.URL)
	catalog := []SKU{{ID: 1, SKUCode: "BRB-WT101", Name: "Wild Turkey 101", SizeML: 750}}

	// Single
	modeToReturn = "single"
	single, raw, err := est.EstimateSingle(context.Background(), []byte("fakejpg"), "image/jpeg", catalog)
	if err != nil {
		t.Fatalf("EstimateSingle: %v", err)
	}
	if lastKey != "test-secret-key" {
		t.Fatalf("expected x-goog-api-key header, got %q", lastKey)
	}
	if lastPath != "/v1beta/models/gemini-3.5-flash-lite:generateContent" {
		t.Fatalf("unexpected endpoint path: %s", lastPath)
	}
	if lastReq.GenerationConfig.ResponseMimeType != "application/json" {
		t.Fatalf("expected application/json responseMimeType")
	}
	if lastReq.GenerationConfig.ResponseSchema["type"] != "OBJECT" {
		t.Fatalf("expected uppercase OBJECT schema type")
	}
	if len(lastReq.Contents) == 0 || len(lastReq.Contents[0].Parts) < 2 || lastReq.Contents[0].Parts[0].InlineData == nil {
		t.Fatalf("expected inline_data and text parts")
	}
	if single.FillTenths != 0.6 || single.SKUCode != "BRB-WT101" || raw == "" {
		t.Fatalf("unexpected single estimate: %+v raw=%q", single, raw)
	}

	// Shelf
	modeToReturn = "shelf"
	shelf, _, err := est.EstimateShelf(context.Background(), []byte("fakejpg"), "image/jpeg", catalog)
	if err != nil {
		t.Fatalf("EstimateShelf: %v", err)
	}
	if len(shelf) != 2 {
		t.Fatalf("expected 2 shelf bottles, got %d", len(shelf))
	}
	if shelf[0].FillTenths != 0.7 {
		t.Fatalf("expected snapped 0.7, got %.1f", shelf[0].FillTenths)
	}
	if !shelf[1].IsOpaque || shelf[1].Confidence != "low" || !shelf[1].NeedsSingleShot {
		t.Fatalf("opaque shelf bottle should be forced low conf + needs_single_shot: %+v", shelf[1])
	}

	// Error response
	modeToReturn = "error"
	if _, _, err := est.EstimateSingle(context.Background(), []byte("fakejpg"), "image/jpeg", catalog); err == nil || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("expected API error with message, got %v", err)
	}
}
