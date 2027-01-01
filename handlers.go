package main

import (
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxUploadBytes = 32 << 20 // 32 MB

var safeFilenameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

type app struct {
	db     *sql.DB
	cfg    *Config
	vision VisionEstimator
	tmpl   *template.Template
}

func newApp(db *sql.DB, cfg *Config, vision VisionEstimator, tmplFS embed.FS) (*app, error) {
	funcs := template.FuncMap{
		"fmtTenth": func(v float64) string {
			return fmt.Sprintf("%.1f", v)
		},
		"fmtMAE": func(v float64) string {
			return fmt.Sprintf("%.2f", v)
		},
		"fmtPct": func(v float64) string {
			return fmt.Sprintf("%.0f%%", v)
		},
		"fmtMS": func(v float64) string {
			if v <= 0 {
				return "—"
			}
			if v >= 1000 {
				return fmt.Sprintf("%.1fs", v/1000.0)
			}
			return fmt.Sprintf("%.0fms", v)
		},
		"shortTime": func(raw string) string {
			if raw == "" {
				return ""
			}
			if len(raw) >= 16 {
				return raw[:16]
			}
			return raw
		},
		"isMode": func(a, b string) bool {
			return a == b
		},
		"skuMatch": func(id *int64, target int64) bool {
			return id != nil && *id == target
		},
	}

	tmpl, err := template.New("").Funcs(funcs).ParseFS(tmplFS, "templates/*.html")
	if err != nil {
		return nil, err
	}

	return &app{
		db:     db,
		cfg:    cfg,
		vision: vision,
		tmpl:   tmpl,
	}, nil
}

func (a *app) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func (a *app) resolveActiveSession(r *http.Request) (*Session, []Session, error) {
	sessions, err := listSessions(a.db)
	if err != nil {
		return nil, nil, err
	}

	if q := r.URL.Query().Get("session"); q != "" {
		if id, err := strconv.ParseInt(q, 10, 64); err == nil && id > 0 {
			if s, err := getSession(a.db, id); err == nil {
				return s, sessions, nil
			}
		}
	}

	if len(sessions) > 0 {
		s := sessions[0]
		return &s, sessions, nil
	}

	def, err := ensureDefaultSession(a.db)
	if err != nil {
		return nil, nil, err
	}
	return def, []Session{*def}, nil
}

func (a *app) handleScanPage(w http.ResponseWriter, r *http.Request) {
	active, sessions, err := a.resolveActiveSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	skus, err := listSKUs(a.db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	a.render(w, "scan.html", map[string]any{
		"Nav":           "scan",
		"ActiveSession": active,
		"Sessions":      sessions,
		"SKUs":          skus,
		"VisionEnabled": a.vision.Enabled(),
		"ModelName":     a.vision.ModelName(),
	})
}

type scanCountPayload struct {
	ID             int64   `json:"id"`
	MatchedSKUID   *int64  `json:"matched_sku_id"`
	SKUCode        string  `json:"sku_code"`
	SKUName        string  `json:"sku_name"`
	DetectedName   string  `json:"detected_name"`
	Brand          string  `json:"brand"`
	Category       string  `json:"category"`
	SizeML         int     `json:"size_ml"`
	AIEstimate     float64 `json:"ai_estimate"`
	FinalValue     float64 `json:"final_value"`
	Confidence     string  `json:"confidence"`
	IsOpaque       bool    `json:"is_opaque"`
	VisualCue      string  `json:"visual_cue"`
	NeedsFollowup  bool    `json:"needs_followup"`
	PositionIndex  int     `json:"position_index"`
	ReplaceCountID int64   `json:"replace_count_id"`
}

func (a *app) handleAPIScan(w http.ResponseWriter, r *http.Request) {
	if !a.vision.Enabled() {
		writeJSONError(w, http.StatusServiceUnavailable, "GEMINI_API_KEY is not set. Add it to .env and restart ullage.")
		return
	}

	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeJSONError(w, http.StatusBadRequest, "could not parse upload: "+err.Error())
		return
	}

	mode := strings.ToLower(strings.TrimSpace(r.FormValue("mode")))
	if mode != "shelf" {
		mode = "single"
	}

	var sessionID int64
	if raw := r.FormValue("session_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid session_id")
			return
		}
		sessionID = id
	} else {
		def, err := ensureDefaultSession(a.db)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		sessionID = def.ID
	}

	if _, err := getSession(a.db, sessionID); err != nil {
		writeJSONError(w, http.StatusNotFound, "session not found")
		return
	}

	var replaceCountID int64
	if raw := r.FormValue("replace_count_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid replace_count_id")
			return
		}
		replaceCountID = id
	}

	file, header, err := r.FormFile("photo")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "photo file is required")
		return
	}
	defer file.Close()

	imgBytes, err := io.ReadAll(io.LimitReader(file, 20<<20))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "could not read photo: "+err.Error())
		return
	}
	if len(imgBytes) == 0 {
		writeJSONError(w, http.StatusBadRequest, "photo file is empty")
		return
	}

	mimeType := header.Header.Get("Content-Type")
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = http.DetectContentType(imgBytes)
	}
	if !strings.HasPrefix(mimeType, "image/") {
		writeJSONError(w, http.StatusBadRequest, "uploaded file must be an image")
		return
	}

	filename, err := saveUploadedPhoto(a.cfg.PhotoDir, mimeType, imgBytes)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save photo: "+err.Error())
		return
	}

	catalog, err := listSKUs(a.db)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	start := time.Now()
	var estimates []BottleEstimate
	var rawJSON string

	if mode == "shelf" {
		estimates, rawJSON, err = a.vision.EstimateShelf(r.Context(), imgBytes, mimeType, catalog)
	} else {
		var single *BottleEstimate
		single, rawJSON, err = a.vision.EstimateSingle(r.Context(), imgBytes, mimeType, catalog)
		if err == nil && single != nil {
			estimates = []BottleEstimate{*single}
		}
	}
	latencyMS := time.Since(start).Milliseconds()

	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "vision estimate failed: "+err.Error())
		return
	}

	scanID, err := createScan(a.db, Scan{
		SessionID:       sessionID,
		Mode:            mode,
		PhotoPath:       filename,
		ModelName:       a.vision.ModelName(),
		LatencyMS:       latencyMS,
		RawResponseJSON: rawJSON,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	payloads := make([]scanCountPayload, 0, len(estimates))
	for _, est := range estimates {
		matched := matchCatalogSKU(est, catalog)
		var skuID *int64
		skuCode := est.SKUCode
		skuName := ""
		isOpaque := est.IsOpaque
		sizeML := est.SizeML
		brand := est.Brand
		category := est.Category

		if matched != nil {
			id := matched.ID
			skuID = &id
			skuCode = matched.SKUCode
			skuName = matched.Name
			if matched.IsOpaque {
				isOpaque = true
			}
			if matched.SizeML > 0 {
				sizeML = matched.SizeML
			}
			if matched.Brand != "" {
				brand = matched.Brand
			}
			if matched.Category != "" {
				category = matched.Category
			}
		} else {
			skuCode = ""
		}

		needsFollowup := est.NeedsSingleShot || (mode == "shelf" && isOpaque)
		if mode == "single" && est.IsOpaque {
			needsFollowup = false
		}

		countID, err := createCount(a.db, Count{
			SessionID:     sessionID,
			ScanID:        scanID,
			SKUID:         skuID,
			DetectedName:  est.DetectedName,
			AIEstimate:    est.FillTenths,
			FinalValue:    est.FillTenths,
			Confidence:    est.Confidence,
			IsOpaque:      isOpaque,
			VisualCue:     est.VisualCue,
			NeedsFollowup: needsFollowup,
			PositionIndex: est.PositionIndex,
			Status:        "pending",
		})
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}

		payloads = append(payloads, scanCountPayload{
			ID:             countID,
			MatchedSKUID:   skuID,
			SKUCode:        skuCode,
			SKUName:        skuName,
			DetectedName:   est.DetectedName,
			Brand:          brand,
			Category:       category,
			SizeML:         sizeML,
			AIEstimate:     snapToTenths(est.FillTenths),
			FinalValue:     snapToTenths(est.FillTenths),
			Confidence:     normalizeConfidence(est.Confidence),
			IsOpaque:       isOpaque,
			VisualCue:      est.VisualCue,
			NeedsFollowup:  needsFollowup,
			PositionIndex:  est.PositionIndex,
			ReplaceCountID: replaceCountID,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scan_id":    scanID,
		"session_id": sessionID,
		"mode":       mode,
		"photo_url":  "/photos/" + filename,
		"latency_ms": latencyMS,
		"model":      a.vision.ModelName(),
		"counts":     payloads,
	})
}

func saveUploadedPhoto(dir, mimeType string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ext := ".jpg"
	switch strings.ToLower(mimeType) {
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	case "image/heic", "image/heif":
		ext = ".heic"
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s_%s%s", time.Now().Format("20060102_150405"), hex.EncodeToString(buf), ext)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		return "", err
	}
	return name, nil
}

type confirmCountRequest struct {
	SKUID          *int64  `json:"sku_id"`
	CreateSKU      bool    `json:"create_sku"`
	SKUCode        string  `json:"sku_code"`
	Name           string  `json:"name"`
	Brand          string  `json:"brand"`
	Category       string  `json:"category"`
	SizeML         int     `json:"size_ml"`
	IsOpaque       bool    `json:"is_opaque"`
	FinalValue     float64 `json:"final_value"`
	ReplaceCountID int64   `json:"replace_count_id"`
}

func (a *app) handleAPIConfirmCount(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid count id")
		return
	}

	var req confirmCountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}

	skuID := req.SKUID
	var createdSKU *SKU
	if req.CreateSKU && strings.TrimSpace(req.Name) != "" {
		newID, newCode, err := createQuickSKU(a.db, SKU{
			SKUCode:  req.SKUCode,
			Name:     req.Name,
			Brand:    req.Brand,
			Category: req.Category,
			SizeML:   req.SizeML,
			IsOpaque: req.IsOpaque,
		})
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "could not create SKU: "+err.Error())
			return
		}
		skuID = &newID
		sizeML := req.SizeML
		if sizeML <= 0 {
			sizeML = 750
		}
		createdSKU = &SKU{
			ID:       newID,
			SKUCode:  newCode,
			Name:     strings.TrimSpace(req.Name),
			Brand:    strings.TrimSpace(req.Brand),
			Category: strings.TrimSpace(req.Category),
			SizeML:   sizeML,
			IsOpaque: req.IsOpaque,
		}
	}

	overridden, snapped, confirmedCount, err := confirmCount(a.db, id, skuID, req.FinalValue, req.ReplaceCountID)
	if err == sql.ErrNoRows {
		writeJSONError(w, http.StatusNotFound, "count not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                      true,
		"sku_id":                  skuID,
		"created_sku":             createdSKU,
		"final_value":             snapped,
		"was_overridden":          overridden,
		"session_confirmed_count": confirmedCount,
	})
}

func (a *app) handleAPIDiscardCount(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid count id")
		return
	}
	if err := discardCount(a.db, id); err == sql.ErrNoRows {
		writeJSONError(w, http.StatusNotFound, "count not found")
		return
	} else if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *app) handlePhoto(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("filename")
	if name == "" || strings.Contains(name, "..") || !safeFilenameRe.MatchString(name) {
		http.Error(w, "invalid filename", http.StatusBadRequest)
		return
	}
	cleanDir := filepath.Clean(a.cfg.PhotoDir)
	fullPath := filepath.Join(cleanDir, name)
	if !strings.HasPrefix(filepath.Clean(fullPath), cleanDir+string(filepath.Separator)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	http.ServeFile(w, r, fullPath)
}

func (a *app) handleCatalogPage(w http.ResponseWriter, r *http.Request) {
	skus, err := listSKUs(a.db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.render(w, "catalog.html", map[string]any{
		"Nav":     "catalog",
		"SKUs":    skus,
		"Message": r.URL.Query().Get("msg"),
		"Error":   r.URL.Query().Get("err"),
	})
}

func (a *app) handleCatalogAdd(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/catalog?err=Invalid+form", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, "/catalog?err=Bottle+name+is+required", http.StatusSeeOther)
		return
	}

	inserted, err := upsertSKU(a.db, SKU{
		SKUCode:       r.FormValue("sku_code"),
		Name:          name,
		Brand:         r.FormValue("brand"),
		Category:      r.FormValue("category"),
		SizeML:        parseSizeML(r.FormValue("size_ml")),
		IsOpaque:      r.FormValue("is_opaque") == "1" || r.FormValue("is_opaque") == "on",
		GeometryNotes: r.FormValue("geometry_notes"),
		UPC:           r.FormValue("upc"),
	})
	if err != nil {
		http.Redirect(w, r, "/catalog?err="+err.Error(), http.StatusSeeOther)
		return
	}
	msg := "Updated+SKU"
	if inserted {
		msg = "Added+SKU"
	}
	http.Redirect(w, r, "/catalog?msg="+msg, http.StatusSeeOther)
}

func (a *app) handleCatalogImport(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		http.Redirect(w, r, "/catalog?err=Could+not+read+CSV+upload", http.StatusSeeOther)
		return
	}
	file, _, err := r.FormFile("csv")
	if err != nil {
		http.Redirect(w, r, "/catalog?err=Choose+a+CSV+file+to+import", http.StatusSeeOther)
		return
	}
	defer file.Close()

	skus, err := parseCatalogCSV(file)
	if err != nil {
		http.Redirect(w, r, "/catalog?err="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	var added, updated int
	for _, s := range skus {
		ins, err := upsertSKU(a.db, s)
		if err != nil {
			http.Redirect(w, r, "/catalog?err="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
			return
		}
		if ins {
			added++
		} else {
			updated++
		}
	}

	msg := fmt.Sprintf("Imported+%d+new,+%d+updated", added, updated)
	http.Redirect(w, r, "/catalog?msg="+msg, http.StatusSeeOther)
}

func (a *app) handleCatalogDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid sku id", http.StatusBadRequest)
		return
	}
	if err := deleteSKU(a.db, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/catalog?msg=Deleted+SKU", http.StatusSeeOther)
}

func (a *app) handleCatalogTemplateCSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ullage-catalog-template.csv"`)
	if err := writeCatalogTemplateCSV(w); err != nil {
		log.Printf("catalog template csv: %v", err)
	}
}

func (a *app) handleSessionsPage(w http.ResponseWriter, r *http.Request) {
	sessions, err := listSessions(a.db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.render(w, "sessions.html", map[string]any{
		"Nav":      "sessions",
		"Sessions": sessions,
	})
}

func (a *app) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "Inventory " + time.Now().Format("Jan 2 15:04")
	}
	id, err := createSession(a.db, name, r.FormValue("notes"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.FormValue("redirect") == "sessions" {
		http.Redirect(w, r, fmt.Sprintf("/sessions/%d", id), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/?session=%d", id), http.StatusSeeOther)
}

func (a *app) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid session id", http.StatusBadRequest)
		return
	}
	sess, err := getSession(a.db, id)
	if err == sql.ErrNoRows {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	summary, err := sessionInventorySummary(a.db, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	counts, err := listSessionCounts(a.db, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	stats, err := computeAccuracyStats(a.db, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	a.render(w, "session_detail.html", map[string]any{
		"Nav":     "sessions",
		"Session": sess,
		"Summary": summary,
		"Counts":  counts,
		"Stats":   stats,
	})
}

func (a *app) handleSessionExportCSV(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid session id", http.StatusBadRequest)
		return
	}
	rows, err := sessionInventorySummary(a.db, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ullage-session-%d-inventory.csv"`, id))
	if err := writeSessionInventoryCSV(w, rows); err != nil {
		log.Printf("export csv: %v", err)
	}
}

func (a *app) handleSessionBenchmarkCSV(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid session id", http.StatusBadRequest)
		return
	}
	rows, err := sessionBenchmarkRows(a.db, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ullage-session-%d-benchmark.csv"`, id))
	if err := writeSessionBenchmarkCSV(w, rows); err != nil {
		log.Printf("benchmark csv: %v", err)
	}
}

func (a *app) handleAccuracyPage(w http.ResponseWriter, r *http.Request) {
	var sessionID int64
	if q := r.URL.Query().Get("session"); q != "" {
		if id, err := strconv.ParseInt(q, 10, 64); err == nil && id > 0 {
			sessionID = id
		}
	}

	sessions, err := listSessions(a.db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	stats, err := computeAccuracyStats(a.db, sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	a.render(w, "accuracy.html", map[string]any{
		"Nav":       "accuracy",
		"Sessions":  sessions,
		"SessionID": sessionID,
		"Stats":     stats,
	})
}
