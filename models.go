package main

import (
	"math"
	"strings"
)

type SKU struct {
	ID            int64  `json:"id"`
	SKUCode       string `json:"sku_code"`
	Name          string `json:"name"`
	Brand         string `json:"brand"`
	Category      string `json:"category"`
	SizeML        int    `json:"size_ml"`
	IsOpaque      bool   `json:"is_opaque"`
	GeometryNotes string `json:"geometry_notes"`
	UPC           string `json:"upc"`
	CreatedAt     string `json:"created_at"`
}

type Session struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	StartedAt      string `json:"started_at"`
	CompletedAt    string `json:"completed_at"`
	Notes          string `json:"notes"`
	ConfirmedCount int    `json:"confirmed_count"`
	PendingCount   int    `json:"pending_count"`
	ScanCount      int    `json:"scan_count"`
}

type Scan struct {
	ID              int64  `json:"id"`
	SessionID       int64  `json:"session_id"`
	Mode            string `json:"mode"`
	PhotoPath       string `json:"photo_path"`
	ModelName       string `json:"model_name"`
	LatencyMS       int64  `json:"latency_ms"`
	RawResponseJSON string `json:"raw_response_json"`
	CreatedAt       string `json:"created_at"`
}

type Count struct {
	ID            int64   `json:"id"`
	SessionID     int64   `json:"session_id"`
	ScanID        int64   `json:"scan_id"`
	SKUID         *int64  `json:"sku_id"`
	DetectedName  string  `json:"detected_name"`
	AIEstimate    float64 `json:"ai_estimate"`
	FinalValue    float64 `json:"final_value"`
	Confidence    string  `json:"confidence"`
	IsOpaque      bool    `json:"is_opaque"`
	VisualCue     string  `json:"visual_cue"`
	WasOverridden bool    `json:"was_overridden"`
	NeedsFollowup bool    `json:"needs_followup"`
	PositionIndex int     `json:"position_index"`
	Status        string  `json:"status"`
	ConfirmedAt   string  `json:"confirmed_at"`
	CreatedAt     string  `json:"created_at"`
}

type CountView struct {
	ID            int64
	SessionID     int64
	ScanID        int64
	SKUID         *int64
	SKUCode       string
	SKUName       string
	Brand         string
	Category      string
	SizeML        int
	DetectedName  string
	Mode          string
	PhotoPath     string
	LatencyMS     int64
	AIEstimate    float64
	FinalValue    float64
	AbsError      float64
	Confidence    string
	IsOpaque      bool
	VisualCue     string
	WasOverridden bool
	NeedsFollowup bool
	PositionIndex int
	Status        string
	ConfirmedAt   string
}

type SessionSummaryRow struct {
	SKUID           *int64
	SKUCode         string
	Name            string
	Brand           string
	Category        string
	SizeML          int
	Remaining       float64
	BottlesCounted  int
	AIAvg           float64
	OverriddenCount int
}

type BenchmarkRow struct {
	CountID       int64
	SessionID     int64
	Mode          string
	SKUCode       string
	SKUName       string
	DetectedName  string
	AIEstimate    float64
	FinalValue    float64
	AbsError      float64
	Confidence    string
	IsOpaque      bool
	WasOverridden bool
	Status        string
	LatencyMS     int64
	VisualCue     string
}

type ModeStats struct {
	Mode         string
	Count        int
	SKUMatchRate float64
	MAE          float64
	ExactPct     float64
	WithinOnePct float64
	AvgLatencyMS float64
}

type CategoryStats struct {
	Label        string
	Count        int
	MAE          float64
	ExactPct     float64
	WithinOnePct float64
	OverridePct  float64
}

type DiscrepancyRow struct {
	CountID     int64
	SessionID   int64
	Mode        string
	DisplayName string
	SKUCode     string
	PhotoPath   string
	AIEstimate  float64
	FinalValue  float64
	AbsError    float64
	Confidence  string
	IsOpaque    bool
	VisualCue   string
}

type AccuracyStats struct {
	TotalConfirmed int
	SKUMatched     int
	SKUMatchRate   float64
	OverrideCount  int
	OverrideRate   float64
	MAE            float64
	ExactPct       float64
	WithinOnePct   float64
	ByMode         []ModeStats
	ByCategory     []CategoryStats
	ByOpacity      []CategoryStats
	Discrepancies  []DiscrepancyRow
}

// snapToTenths clamps v to [0.0, 1.0] and rounds to the nearest 0.1.
func snapToTenths(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.0
	}
	if v < 0 {
		return 0.0
	}
	if v > 1 {
		return 1.0
	}
	rounded := math.Round(v*10) / 10
	if rounded == 0 {
		return 0.0 // avoid -0.0
	}
	return rounded
}

func normalizeConfidence(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "high":
		return "high"
	case "low":
		return "low"
	default:
		return "medium"
	}
}
