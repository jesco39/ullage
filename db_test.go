package main

import (
	"math"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "test.db")
}

func TestDBLifecycleAndAccuracy(t *testing.T) {
	db, err := initDB(newTestDB(t))
	if err != nil {
		t.Fatalf("initDB: %v", err)
	}
	defer db.Close()

	// Upsert insert + update idempotency.
	inserted, err := upsertSKU(db, SKU{
		SKUCode:  "BRB-WT101",
		Name:     "Wild Turkey 101",
		Brand:    "Wild Turkey",
		Category: "Bourbon",
		SizeML:   750,
	})
	if err != nil || !inserted {
		t.Fatalf("expected initial insert true, got inserted=%v err=%v", inserted, err)
	}
	inserted, err = upsertSKU(db, SKU{
		SKUCode:  "BRB-WT101",
		Name:     "Wild Turkey 101 Bourbon",
		Brand:    "Wild Turkey",
		Category: "Bourbon",
		SizeML:   750,
	})
	if err != nil || inserted {
		t.Fatalf("expected update insert=false, got inserted=%v err=%v", inserted, err)
	}

	// Quick SKU auto-generates unique code on collision.
	id1, code1, err := createQuickSKU(db, SKU{Name: "Clase Azul Reposado", Category: "Tequila", IsOpaque: true})
	if err != nil {
		t.Fatalf("createQuickSKU 1: %v", err)
	}
	id2, code2, err := createQuickSKU(db, SKU{Name: "Clase Azul Reposado", Category: "Tequila", IsOpaque: true})
	if err != nil {
		t.Fatalf("createQuickSKU 2: %v", err)
	}
	if id1 == id2 || code1 == code2 {
		t.Fatalf("expected distinct quick SKUs, got (%d,%s) and (%d,%s)", id1, code1, id2, code2)
	}

	skus, err := listSKUs(db)
	if err != nil || len(skus) != 3 {
		t.Fatalf("expected 3 skus, got %d err=%v", len(skus), err)
	}
	var wtID int64
	for _, s := range skus {
		if s.SKUCode == "BRB-WT101" {
			wtID = s.ID
		}
	}

	sess, err := ensureDefaultSession(db)
	if err != nil {
		t.Fatalf("ensureDefaultSession: %v", err)
	}

	// Single scan matching AI exactly (0.6 -> 0.6).
	singleScanID, err := createScan(db, Scan{SessionID: sess.ID, Mode: "single", PhotoPath: "a.jpg", ModelName: "mock", LatencyMS: 1200})
	if err != nil {
		t.Fatalf("createScan single: %v", err)
	}
	c1, err := createCount(db, Count{
		SessionID:    sess.ID,
		ScanID:       singleScanID,
		SKUID:        &wtID,
		DetectedName: "Wild Turkey 101 Bourbon",
		AIEstimate:   0.62,
		FinalValue:   0.62,
		Confidence:   "high",
	})
	if err != nil {
		t.Fatalf("createCount c1: %v", err)
	}
	overridden, snapped, confirmedCount, err := confirmCount(db, c1, &wtID, 0.6, 0)
	if err != nil {
		t.Fatalf("confirmCount c1: %v", err)
	}
	if overridden || snapped != 0.6 || confirmedCount != 1 {
		t.Fatalf("unexpected c1 result: overridden=%v snapped=%.1f confirmed=%d", overridden, snapped, confirmedCount)
	}

	// Shelf scan creates a bottle that gets replaced by a single retake.
	shelfScanID, err := createScan(db, Scan{SessionID: sess.ID, Mode: "shelf", PhotoPath: "shelf.jpg", ModelName: "mock", LatencyMS: 2400})
	if err != nil {
		t.Fatalf("createScan shelf: %v", err)
	}
	cShelf, err := createCount(db, Count{
		SessionID:     sess.ID,
		ScanID:        shelfScanID,
		SKUID:         &id1,
		DetectedName:  "Clase Azul Reposado",
		AIEstimate:    0.5,
		FinalValue:    0.5,
		Confidence:    "low",
		IsOpaque:      true,
		NeedsFollowup: true,
		PositionIndex: 1,
	})
	if err != nil {
		t.Fatalf("createCount cShelf: %v", err)
	}
	// Confirm shelf bottle initially, then replace it via single-bottle retake.
	if _, _, _, err := confirmCount(db, cShelf, &id1, 0.5, 0); err != nil {
		t.Fatalf("confirmCount cShelf: %v", err)
	}

	cRetake, err := createCount(db, Count{
		SessionID:    sess.ID,
		ScanID:       singleScanID,
		SKUID:        &id1,
		DetectedName: "Clase Azul Reposado",
		AIEstimate:   0.5,
		FinalValue:   0.5,
		Confidence:   "low",
		IsOpaque:     true,
		VisualCue:    "opaque ceramic bottle",
	})
	if err != nil {
		t.Fatalf("createCount cRetake: %v", err)
	}
	overridden, snapped, confirmedCount, err = confirmCount(db, cRetake, &id1, 0.8, cShelf)
	if err != nil {
		t.Fatalf("confirmCount cRetake: %v", err)
	}
	if !overridden || snapped != 0.8 || confirmedCount != 2 {
		t.Fatalf("unexpected retake result: overridden=%v snapped=%.1f confirmed=%d", overridden, snapped, confirmedCount)
	}

	// Verify old shelf count is marked replaced.
	old, err := getCount(db, cShelf)
	if err != nil || old.Status != "replaced" {
		t.Fatalf("expected cShelf status replaced, got %+v err=%v", old, err)
	}

	// Also add an unmatched shelf bottle within ±0.1.
	cUnmatched, err := createCount(db, Count{
		SessionID:    sess.ID,
		ScanID:       shelfScanID,
		DetectedName: "Mystery Gin",
		AIEstimate:   0.4,
		FinalValue:   0.4,
		Confidence:   "low",
	})
	if err != nil {
		t.Fatalf("createCount unmatched: %v", err)
	}
	if _, _, _, err := confirmCount(db, cUnmatched, nil, 0.3, 0); err != nil {
		t.Fatalf("confirmCount unmatched: %v", err)
	}

	summary, err := sessionInventorySummary(db, sess.ID)
	if err != nil {
		t.Fatalf("sessionInventorySummary: %v", err)
	}
	if len(summary) != 3 {
		t.Fatalf("expected 3 summary rows (replaced excluded), got %d", len(summary))
	}

	stats, err := computeAccuracyStats(db, sess.ID)
	if err != nil {
		t.Fatalf("computeAccuracyStats: %v", err)
	}
	if stats.TotalConfirmed != 3 {
		t.Fatalf("expected 3 confirmed, got %d", stats.TotalConfirmed)
	}
	if stats.SKUMatched != 2 {
		t.Fatalf("expected 2 sku matched, got %d", stats.SKUMatched)
	}
	if stats.OverrideCount != 2 {
		t.Fatalf("expected 2 overrides, got %d", stats.OverrideCount)
	}
	// Errors: 0.0, 0.3, 0.1 -> MAE = 0.4/3 = 0.1333...
	wantMAE := 0.4 / 3.0
	if math.Abs(stats.MAE-wantMAE) > 0.01 {
		t.Fatalf("expected MAE ~%.3f, got %.3f", wantMAE, stats.MAE)
	}
	if len(stats.ByMode) != 2 {
		t.Fatalf("expected both single and shelf mode stats, got %d", len(stats.ByMode))
	}
	if len(stats.Discrepancies) != 2 {
		t.Fatalf("expected 2 discrepancies, got %d", len(stats.Discrepancies))
	}
	if stats.Discrepancies[0].AbsError < stats.Discrepancies[1].AbsError {
		t.Fatalf("discrepancies should be sorted descending by error")
	}

	bench, err := sessionBenchmarkRows(db, sess.ID)
	if err != nil || len(bench) != 4 {
		t.Fatalf("expected 4 benchmark rows (including replaced), got %d err=%v", len(bench), err)
	}
}
