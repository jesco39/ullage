package main

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
)

func initDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS skus (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			sku_code       TEXT NOT NULL UNIQUE,
			name           TEXT NOT NULL,
			brand          TEXT NOT NULL DEFAULT '',
			category       TEXT NOT NULL DEFAULT '',
			size_ml        INTEGER NOT NULL DEFAULT 750,
			is_opaque      INTEGER NOT NULL DEFAULT 0,
			geometry_notes TEXT NOT NULL DEFAULT '',
			upc            TEXT NOT NULL DEFAULT '',
			created_at     TEXT NOT NULL DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS sessions (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			started_at   TEXT NOT NULL DEFAULT (datetime('now')),
			completed_at TEXT,
			notes        TEXT NOT NULL DEFAULT ''
		);

		CREATE TABLE IF NOT EXISTS scans (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id        INTEGER NOT NULL REFERENCES sessions(id),
			mode              TEXT NOT NULL CHECK (mode IN ('single', 'shelf')),
			photo_path        TEXT NOT NULL DEFAULT '',
			model_name        TEXT NOT NULL DEFAULT '',
			latency_ms        INTEGER NOT NULL DEFAULT 0,
			raw_response_json TEXT NOT NULL DEFAULT '',
			created_at        TEXT NOT NULL DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS counts (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id     INTEGER NOT NULL REFERENCES sessions(id),
			scan_id        INTEGER REFERENCES scans(id),
			sku_id         INTEGER REFERENCES skus(id) ON DELETE SET NULL,
			detected_name  TEXT NOT NULL DEFAULT '',
			ai_estimate    REAL NOT NULL,
			final_value    REAL NOT NULL,
			confidence     TEXT NOT NULL DEFAULT 'medium',
			is_opaque      INTEGER NOT NULL DEFAULT 0,
			visual_cue     TEXT NOT NULL DEFAULT '',
			was_overridden INTEGER NOT NULL DEFAULT 0,
			needs_followup INTEGER NOT NULL DEFAULT 0,
			position_index INTEGER NOT NULL DEFAULT 0,
			status         TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'confirmed', 'replaced')),
			confirmed_at   TEXT,
			created_at     TEXT NOT NULL DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS auth_sessions (
			token      TEXT PRIMARY KEY,
			expires_at TEXT NOT NULL
		);

		CREATE INDEX IF NOT EXISTS idx_counts_session_status ON counts (session_id, status);
		CREATE INDEX IF NOT EXISTS idx_counts_sku ON counts (sku_id);
		CREATE INDEX IF NOT EXISTS idx_scans_session ON scans (session_id);
	`)
	if err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullInt64(p *int64) any {
	if p == nil || *p <= 0 {
		return nil
	}
	return *p
}

func listSKUs(db *sql.DB) ([]SKU, error) {
	rows, err := db.Query(`
		SELECT id, sku_code, name, brand, category, size_ml, is_opaque, geometry_notes, upc, created_at
		FROM skus
		ORDER BY LOWER(category), LOWER(name), id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SKU
	for rows.Next() {
		var s SKU
		var opaque int
		if err := rows.Scan(&s.ID, &s.SKUCode, &s.Name, &s.Brand, &s.Category, &s.SizeML, &opaque, &s.GeometryNotes, &s.UPC, &s.CreatedAt); err != nil {
			return nil, err
		}
		s.IsOpaque = opaque != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

func getSKU(db *sql.DB, id int64) (*SKU, error) {
	var s SKU
	var opaque int
	err := db.QueryRow(`
		SELECT id, sku_code, name, brand, category, size_ml, is_opaque, geometry_notes, upc, created_at
		FROM skus WHERE id = ?
	`, id).Scan(&s.ID, &s.SKUCode, &s.Name, &s.Brand, &s.Category, &s.SizeML, &opaque, &s.GeometryNotes, &s.UPC, &s.CreatedAt)
	if err != nil {
		return nil, err
	}
	s.IsOpaque = opaque != 0
	return &s, nil
}

// upsertSKU inserts or updates a SKU keyed by sku_code. Returns whether a new
// row was inserted (true) vs updated (false).
func upsertSKU(db *sql.DB, s SKU) (bool, error) {
	code := strings.TrimSpace(s.SKUCode)
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return false, fmt.Errorf("sku name is required")
	}
	if code == "" {
		code = slugifySKU(name)
	}
	sizeML := s.SizeML
	if sizeML <= 0 {
		sizeML = 750
	}

	var existingID int64
	err := db.QueryRow(`SELECT id FROM skus WHERE sku_code = ?`, code).Scan(&existingID)
	if err == sql.ErrNoRows {
		_, err = db.Exec(`
			INSERT INTO skus (sku_code, name, brand, category, size_ml, is_opaque, geometry_notes, upc)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, code, name, strings.TrimSpace(s.Brand), strings.TrimSpace(s.Category), sizeML, boolToInt(s.IsOpaque), strings.TrimSpace(s.GeometryNotes), strings.TrimSpace(s.UPC))
		return err == nil, err
	}
	if err != nil {
		return false, err
	}

	_, err = db.Exec(`
		UPDATE skus SET
			name = ?,
			brand = ?,
			category = ?,
			size_ml = ?,
			is_opaque = ?,
			geometry_notes = ?,
			upc = ?
		WHERE id = ?
	`, name, strings.TrimSpace(s.Brand), strings.TrimSpace(s.Category), sizeML, boolToInt(s.IsOpaque), strings.TrimSpace(s.GeometryNotes), strings.TrimSpace(s.UPC), existingID)
	return false, err
}

func createQuickSKU(db *sql.DB, s SKU) (int64, string, error) {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return 0, "", fmt.Errorf("sku name is required")
	}
	baseCode := strings.TrimSpace(s.SKUCode)
	if baseCode == "" {
		baseCode = slugifySKU(name)
	}
	sizeML := s.SizeML
	if sizeML <= 0 {
		sizeML = 750
	}

	code := baseCode
	for i := 2; i < 1000; i++ {
		var exists int
		err := db.QueryRow(`SELECT COUNT(*) FROM skus WHERE sku_code = ?`, code).Scan(&exists)
		if err != nil {
			return 0, "", err
		}
		if exists == 0 {
			break
		}
		code = fmt.Sprintf("%s-%d", baseCode, i)
	}

	res, err := db.Exec(`
		INSERT INTO skus (sku_code, name, brand, category, size_ml, is_opaque, geometry_notes, upc)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, code, name, strings.TrimSpace(s.Brand), strings.TrimSpace(s.Category), sizeML, boolToInt(s.IsOpaque), strings.TrimSpace(s.GeometryNotes), strings.TrimSpace(s.UPC))
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	return id, code, err
}

func deleteSKU(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM skus WHERE id = ?`, id)
	return err
}

func listSessions(db *sql.DB) ([]Session, error) {
	rows, err := db.Query(`
		SELECT
			s.id,
			s.name,
			s.started_at,
			COALESCE(s.completed_at, ''),
			s.notes,
			COALESCE((SELECT COUNT(*) FROM counts c WHERE c.session_id = s.id AND c.status = 'confirmed'), 0),
			COALESCE((SELECT COUNT(*) FROM counts c WHERE c.session_id = s.id AND c.status = 'pending'), 0),
			COALESCE((SELECT COUNT(*) FROM scans sc WHERE sc.session_id = s.id), 0)
		FROM sessions s
		ORDER BY s.id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.Name, &s.StartedAt, &s.CompletedAt, &s.Notes, &s.ConfirmedCount, &s.PendingCount, &s.ScanCount); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func getSession(db *sql.DB, id int64) (*Session, error) {
	var s Session
	var completed sql.NullString
	err := db.QueryRow(`
		SELECT
			s.id,
			s.name,
			s.started_at,
			s.completed_at,
			s.notes,
			COALESCE((SELECT COUNT(*) FROM counts c WHERE c.session_id = s.id AND c.status = 'confirmed'), 0),
			COALESCE((SELECT COUNT(*) FROM counts c WHERE c.session_id = s.id AND c.status = 'pending'), 0),
			COALESCE((SELECT COUNT(*) FROM scans sc WHERE sc.session_id = s.id), 0)
		FROM sessions s
		WHERE s.id = ?
	`, id).Scan(&s.ID, &s.Name, &s.StartedAt, &completed, &s.Notes, &s.ConfirmedCount, &s.PendingCount, &s.ScanCount)
	if err != nil {
		return nil, err
	}
	s.CompletedAt = completed.String
	return &s, nil
}

func createSession(db *sql.DB, name, notes string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("session name is required")
	}
	res, err := db.Exec(`INSERT INTO sessions (name, notes) VALUES (?, ?)`, name, strings.TrimSpace(notes))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func ensureDefaultSession(db *sql.DB) (*Session, error) {
	var id int64
	err := db.QueryRow(`SELECT id FROM sessions ORDER BY id DESC LIMIT 1`).Scan(&id)
	if err == sql.ErrNoRows {
		id, err = createSession(db, "Initial Collection Test", "Auto-created POC session")
		if err != nil {
			return nil, err
		}
		return getSession(db, id)
	}
	if err != nil {
		return nil, err
	}
	return getSession(db, id)
}

func createScan(db *sql.DB, sc Scan) (int64, error) {
	res, err := db.Exec(`
		INSERT INTO scans (session_id, mode, photo_path, model_name, latency_ms, raw_response_json)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sc.SessionID, sc.Mode, sc.PhotoPath, sc.ModelName, sc.LatencyMS, sc.RawResponseJSON)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func createCount(db *sql.DB, c Count) (int64, error) {
	var scanID any
	if c.ScanID > 0 {
		scanID = c.ScanID
	}
	ai := snapToTenths(c.AIEstimate)
	final := snapToTenths(c.FinalValue)
	status := c.Status
	if status == "" {
		status = "pending"
	}
	conf := normalizeConfidence(c.Confidence)

	res, err := db.Exec(`
		INSERT INTO counts (
			session_id, scan_id, sku_id, detected_name,
			ai_estimate, final_value, confidence, is_opaque,
			visual_cue, was_overridden, needs_followup, position_index, status
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		c.SessionID, scanID, nullInt64(c.SKUID), strings.TrimSpace(c.DetectedName),
		ai, final, conf, boolToInt(c.IsOpaque),
		strings.TrimSpace(c.VisualCue), boolToInt(c.WasOverridden), boolToInt(c.NeedsFollowup), c.PositionIndex, status,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func getCount(db *sql.DB, id int64) (*Count, error) {
	var c Count
	var scanID sql.NullInt64
	var skuID sql.NullInt64
	var confirmedAt sql.NullString
	var opaque, overridden, followup int

	err := db.QueryRow(`
		SELECT id, session_id, scan_id, sku_id, detected_name,
		       ai_estimate, final_value, confidence, is_opaque,
		       visual_cue, was_overridden, needs_followup, position_index,
		       status, confirmed_at, created_at
		FROM counts WHERE id = ?
	`, id).Scan(
		&c.ID, &c.SessionID, &scanID, &skuID, &c.DetectedName,
		&c.AIEstimate, &c.FinalValue, &c.Confidence, &opaque,
		&c.VisualCue, &overridden, &followup, &c.PositionIndex,
		&c.Status, &confirmedAt, &c.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if scanID.Valid {
		c.ScanID = scanID.Int64
	}
	if skuID.Valid {
		v := skuID.Int64
		c.SKUID = &v
	}
	c.IsOpaque = opaque != 0
	c.WasOverridden = overridden != 0
	c.NeedsFollowup = followup != 0
	c.ConfirmedAt = confirmedAt.String
	return &c, nil
}

func confirmCount(db *sql.DB, countID int64, skuID *int64, finalVal float64, replaceCountID int64) (bool, float64, int, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, 0, 0, err
	}
	defer tx.Rollback()

	var sessionID int64
	var aiEstimate float64
	err = tx.QueryRow(`SELECT session_id, ai_estimate FROM counts WHERE id = ?`, countID).Scan(&sessionID, &aiEstimate)
	if err != nil {
		return false, 0, 0, err
	}

	snapped := snapToTenths(finalVal)
	overridden := math.Abs(snapped-aiEstimate) >= 0.05

	_, err = tx.Exec(`
		UPDATE counts SET
			sku_id = ?,
			final_value = ?,
			was_overridden = ?,
			needs_followup = 0,
			status = 'confirmed',
			confirmed_at = datetime('now')
		WHERE id = ?
	`, nullInt64(skuID), snapped, boolToInt(overridden), countID)
	if err != nil {
		return false, 0, 0, err
	}

	if replaceCountID > 0 && replaceCountID != countID {
		_, err = tx.Exec(`UPDATE counts SET status = 'replaced' WHERE id = ? AND session_id = ?`, replaceCountID, sessionID)
		if err != nil {
			return false, 0, 0, err
		}
	}

	var confirmedCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM counts WHERE session_id = ? AND status = 'confirmed'`, sessionID).Scan(&confirmedCount); err != nil {
		return false, 0, 0, err
	}

	if err := tx.Commit(); err != nil {
		return false, 0, 0, err
	}
	return overridden, snapped, confirmedCount, nil
}

func discardCount(db *sql.DB, countID int64) error {
	res, err := db.Exec(`UPDATE counts SET status = 'replaced' WHERE id = ?`, countID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func listSessionCounts(db *sql.DB, sessionID int64) ([]CountView, error) {
	rows, err := db.Query(`
		SELECT
			c.id, c.session_id, COALESCE(c.scan_id, 0), c.sku_id,
			COALESCE(k.sku_code, ''), COALESCE(k.name, ''), COALESCE(k.brand, ''),
			COALESCE(k.category, ''), COALESCE(k.size_ml, 0),
			c.detected_name, COALESCE(sc.mode, 'single'), COALESCE(sc.photo_path, ''),
			COALESCE(sc.latency_ms, 0),
			c.ai_estimate, c.final_value, c.confidence, c.is_opaque,
			c.visual_cue, c.was_overridden, c.needs_followup, c.position_index,
			c.status, COALESCE(c.confirmed_at, '')
		FROM counts c
		LEFT JOIN skus k ON k.id = c.sku_id
		LEFT JOIN scans sc ON sc.id = c.scan_id
		WHERE c.session_id = ? AND c.status != 'replaced'
		ORDER BY c.id DESC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CountView
	for rows.Next() {
		var cv CountView
		var skuID sql.NullInt64
		var opaque, overridden, followup int
		if err := rows.Scan(
			&cv.ID, &cv.SessionID, &cv.ScanID, &skuID,
			&cv.SKUCode, &cv.SKUName, &cv.Brand,
			&cv.Category, &cv.SizeML,
			&cv.DetectedName, &cv.Mode, &cv.PhotoPath,
			&cv.LatencyMS,
			&cv.AIEstimate, &cv.FinalValue, &cv.Confidence, &opaque,
			&cv.VisualCue, &overridden, &followup, &cv.PositionIndex,
			&cv.Status, &cv.ConfirmedAt,
		); err != nil {
			return nil, err
		}
		if skuID.Valid {
			v := skuID.Int64
			cv.SKUID = &v
		}
		cv.IsOpaque = opaque != 0
		cv.WasOverridden = overridden != 0
		cv.NeedsFollowup = followup != 0
		cv.AbsError = math.Abs(cv.FinalValue - cv.AIEstimate)
		out = append(out, cv)
	}
	return out, rows.Err()
}

func sessionInventorySummary(db *sql.DB, sessionID int64) ([]SessionSummaryRow, error) {
	rows, err := db.Query(`
		SELECT
			c.sku_id,
			COALESCE(k.sku_code, ''),
			CASE WHEN k.name IS NOT NULL AND k.name != '' THEN k.name ELSE c.detected_name END AS display_name,
			COALESCE(k.brand, ''),
			COALESCE(k.category, ''),
			COALESCE(k.size_ml, 750),
			SUM(c.final_value),
			COUNT(*),
			AVG(c.ai_estimate),
			SUM(c.was_overridden)
		FROM counts c
		LEFT JOIN skus k ON k.id = c.sku_id
		WHERE c.session_id = ? AND c.status = 'confirmed'
		GROUP BY COALESCE(CAST(c.sku_id AS TEXT), 'unmatched:' || LOWER(c.detected_name))
		ORDER BY LOWER(COALESCE(k.category, '')), LOWER(display_name)
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SessionSummaryRow
	for rows.Next() {
		var r SessionSummaryRow
		var skuID sql.NullInt64
		if err := rows.Scan(
			&skuID, &r.SKUCode, &r.Name, &r.Brand, &r.Category, &r.SizeML,
			&r.Remaining, &r.BottlesCounted, &r.AIAvg, &r.OverriddenCount,
		); err != nil {
			return nil, err
		}
		if skuID.Valid {
			v := skuID.Int64
			r.SKUID = &v
		}
		r.Remaining = math.Round(r.Remaining*10) / 10
		r.AIAvg = math.Round(r.AIAvg*100) / 100
		out = append(out, r)
	}
	return out, rows.Err()
}

func sessionBenchmarkRows(db *sql.DB, sessionID int64) ([]BenchmarkRow, error) {
	rows, err := db.Query(`
		SELECT
			c.id, c.session_id, COALESCE(sc.mode, 'single'),
			COALESCE(k.sku_code, ''), COALESCE(k.name, ''), c.detected_name,
			c.ai_estimate, c.final_value, c.confidence, c.is_opaque,
			c.was_overridden, c.status, COALESCE(sc.latency_ms, 0), c.visual_cue
		FROM counts c
		LEFT JOIN skus k ON k.id = c.sku_id
		LEFT JOIN scans sc ON sc.id = c.scan_id
		WHERE c.session_id = ?
		ORDER BY c.id ASC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []BenchmarkRow
	for rows.Next() {
		var r BenchmarkRow
		var opaque, overridden int
		if err := rows.Scan(
			&r.CountID, &r.SessionID, &r.Mode,
			&r.SKUCode, &r.SKUName, &r.DetectedName,
			&r.AIEstimate, &r.FinalValue, &r.Confidence, &opaque,
			&overridden, &r.Status, &r.LatencyMS, &r.VisualCue,
		); err != nil {
			return nil, err
		}
		r.IsOpaque = opaque != 0
		r.WasOverridden = overridden != 0
		r.AbsError = math.Round(math.Abs(r.FinalValue-r.AIEstimate)*100) / 100
		out = append(out, r)
	}
	return out, rows.Err()
}

func computeAccuracyStats(db *sql.DB, sessionID int64) (*AccuracyStats, error) {
	query := `
		SELECT
			c.id, c.session_id, COALESCE(sc.mode, 'single'),
			c.sku_id, COALESCE(k.sku_code, ''), COALESCE(k.name, ''),
			COALESCE(k.category, ''), c.detected_name, COALESCE(sc.photo_path, ''),
			COALESCE(sc.latency_ms, 0),
			c.ai_estimate, c.final_value, c.confidence, c.is_opaque,
			c.visual_cue, c.was_overridden
		FROM counts c
		LEFT JOIN skus k ON k.id = c.sku_id
		LEFT JOIN scans sc ON sc.id = c.scan_id
		WHERE c.status = 'confirmed'
	`
	var args []any
	if sessionID > 0 {
		query += ` AND c.session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY c.id DESC`

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type accItem struct {
		countID     int64
		sessionID   int64
		mode        string
		skuMatched  bool
		skuCode     string
		displayName string
		category    string
		photoPath   string
		latencyMS   int64
		aiEstimate  float64
		finalValue  float64
		absErr      float64
		confidence  string
		isOpaque    bool
		visualCue   string
		overridden  bool
	}

	var items []accItem
	for rows.Next() {
		var it accItem
		var skuID sql.NullInt64
		var skuName, detectedName string
		var opaque, overridden int
		if err := rows.Scan(
			&it.countID, &it.sessionID, &it.mode,
			&skuID, &it.skuCode, &skuName,
			&it.category, &detectedName, &it.photoPath,
			&it.latencyMS,
			&it.aiEstimate, &it.finalValue, &it.confidence, &opaque,
			&it.visualCue, &overridden,
		); err != nil {
			return nil, err
		}
		it.skuMatched = skuID.Valid
		it.displayName = skuName
		if it.displayName == "" {
			it.displayName = detectedName
		}
		if it.displayName == "" {
			it.displayName = "(unnamed bottle)"
		}
		if strings.TrimSpace(it.category) == "" {
			it.category = "Uncategorized"
		}
		it.isOpaque = opaque != 0
		it.overridden = overridden != 0
		it.absErr = math.Abs(it.finalValue - it.aiEstimate)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	stats := &AccuracyStats{TotalConfirmed: len(items)}
	if len(items) == 0 {
		return stats, nil
	}

	type bucket struct {
		count      int
		skuMatched int
		exact      int
		withinOne  int
		overrides  int
		errSum     float64
		latencySum int64
	}
	modeBuckets := map[string]*bucket{}
	catBuckets := map[string]*bucket{}
	opacityBuckets := map[string]*bucket{}

	var errSum float64
	var exactCount, withinOneCount int
	var discrepancies []DiscrepancyRow

	for _, it := range items {
		errSum += it.absErr
		isExact := it.absErr < 0.05
		isWithinOne := it.absErr <= 0.101
		if isExact {
			exactCount++
		}
		if isWithinOne {
			withinOneCount++
		}
		if it.skuMatched {
			stats.SKUMatched++
		}
		if it.overridden {
			stats.OverrideCount++
		}

		addBucket := func(m map[string]*bucket, key string) {
			b, ok := m[key]
			if !ok {
				b = &bucket{}
				m[key] = b
			}
			b.count++
			if it.skuMatched {
				b.skuMatched++
			}
			if isExact {
				b.exact++
			}
			if isWithinOne {
				b.withinOne++
			}
			if it.overridden {
				b.overrides++
			}
			b.errSum += it.absErr
			b.latencySum += it.latencyMS
		}

		addBucket(modeBuckets, it.mode)
		addBucket(catBuckets, it.category)
		if it.isOpaque {
			addBucket(opacityBuckets, "Opaque")
		} else {
			addBucket(opacityBuckets, "Translucent / Clear")
		}

		if it.absErr >= 0.05 {
			discrepancies = append(discrepancies, DiscrepancyRow{
				CountID:     it.countID,
				SessionID:   it.sessionID,
				Mode:        it.mode,
				DisplayName: it.displayName,
				SKUCode:     it.skuCode,
				PhotoPath:   it.photoPath,
				AIEstimate:  it.aiEstimate,
				FinalValue:  it.finalValue,
				AbsError:    math.Round(it.absErr*10) / 10,
				Confidence:  it.confidence,
				IsOpaque:    it.isOpaque,
				VisualCue:   it.visualCue,
			})
		}
	}

	n := float64(len(items))
	stats.SKUMatchRate = (float64(stats.SKUMatched) / n) * 100
	stats.OverrideRate = (float64(stats.OverrideCount) / n) * 100
	stats.MAE = errSum / n
	stats.ExactPct = (float64(exactCount) / n) * 100
	stats.WithinOnePct = (float64(withinOneCount) / n) * 100

	for _, mode := range []string{"single", "shelf"} {
		b, ok := modeBuckets[mode]
		if !ok || b.count == 0 {
			continue
		}
		bn := float64(b.count)
		stats.ByMode = append(stats.ByMode, ModeStats{
			Mode:         mode,
			Count:        b.count,
			SKUMatchRate: (float64(b.skuMatched) / bn) * 100,
			MAE:          b.errSum / bn,
			ExactPct:     (float64(b.exact) / bn) * 100,
			WithinOnePct: (float64(b.withinOne) / bn) * 100,
			AvgLatencyMS: float64(b.latencySum) / bn,
		})
	}

	for label, b := range catBuckets {
		bn := float64(b.count)
		stats.ByCategory = append(stats.ByCategory, CategoryStats{
			Label:        label,
			Count:        b.count,
			MAE:          b.errSum / bn,
			ExactPct:     (float64(b.exact) / bn) * 100,
			WithinOnePct: (float64(b.withinOne) / bn) * 100,
			OverridePct:  (float64(b.overrides) / bn) * 100,
		})
	}
	sort.Slice(stats.ByCategory, func(i, j int) bool {
		if stats.ByCategory[i].Count != stats.ByCategory[j].Count {
			return stats.ByCategory[i].Count > stats.ByCategory[j].Count
		}
		return stats.ByCategory[i].Label < stats.ByCategory[j].Label
	})

	for _, label := range []string{"Translucent / Clear", "Opaque"} {
		b, ok := opacityBuckets[label]
		if !ok || b.count == 0 {
			continue
		}
		bn := float64(b.count)
		stats.ByOpacity = append(stats.ByOpacity, CategoryStats{
			Label:        label,
			Count:        b.count,
			MAE:          b.errSum / bn,
			ExactPct:     (float64(b.exact) / bn) * 100,
			WithinOnePct: (float64(b.withinOne) / bn) * 100,
			OverridePct:  (float64(b.overrides) / bn) * 100,
		})
	}

	sort.Slice(discrepancies, func(i, j int) bool {
		if discrepancies[i].AbsError != discrepancies[j].AbsError {
			return discrepancies[i].AbsError > discrepancies[j].AbsError
		}
		return discrepancies[i].CountID > discrepancies[j].CountID
	})
	if len(discrepancies) > 15 {
		discrepancies = discrepancies[:15]
	}
	stats.Discrepancies = discrepancies

	return stats, nil
}
