package main

import (
	"embed"
	"io/fs"
	"log"
	"net/http"
	"os"

	_ "modernc.org/sqlite"
)

//go:embed templates/*
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

func buildMux(a *app) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /login", a.handleLogin)
	mux.HandleFunc("POST /login", a.handleLogin)
	mux.HandleFunc("POST /logout", a.handleLogout)

	mux.HandleFunc("GET /", a.requireAuth(a.handleScanPage))
	mux.HandleFunc("POST /api/scan", a.requireAuth(a.handleAPIScan))
	mux.HandleFunc("POST /api/counts/{id}/confirm", a.requireAuth(a.handleAPIConfirmCount))
	mux.HandleFunc("POST /api/counts/{id}/discard", a.requireAuth(a.handleAPIDiscardCount))
	mux.HandleFunc("GET /photos/{filename}", a.requireAuth(a.handlePhoto))

	mux.HandleFunc("GET /catalog", a.requireAuth(a.handleCatalogPage))
	mux.HandleFunc("POST /catalog/add", a.requireAuth(a.handleCatalogAdd))
	mux.HandleFunc("POST /catalog/import", a.requireAuth(a.handleCatalogImport))
	mux.HandleFunc("POST /catalog/{id}/delete", a.requireAuth(a.handleCatalogDelete))
	mux.HandleFunc("GET /catalog/template.csv", a.requireAuth(a.handleCatalogTemplateCSV))

	mux.HandleFunc("GET /sessions", a.requireAuth(a.handleSessionsPage))
	mux.HandleFunc("POST /sessions", a.requireAuth(a.handleCreateSession))
	mux.HandleFunc("GET /sessions/{id}", a.requireAuth(a.handleSessionDetail))
	mux.HandleFunc("GET /sessions/{id}/export.csv", a.requireAuth(a.handleSessionExportCSV))
	mux.HandleFunc("GET /sessions/{id}/benchmark.csv", a.requireAuth(a.handleSessionBenchmarkCSV))

	mux.HandleFunc("GET /accuracy", a.requireAuth(a.handleAccuracyPage))

	staticSub, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticSub)))

	return mux
}

func main() {
	cfg := loadConfig()

	db, err := initDB(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()
	cleanExpiredAuthSessions(db)

	if err := os.MkdirAll(cfg.PhotoDir, 0o755); err != nil {
		log.Fatalf("photo dir: %v", err)
	}

	vision := newGeminiEstimator(cfg.GeminiAPIKey, cfg.GeminiModel, cfg.GeminiBaseURL)
	if !vision.Enabled() {
		log.Print("warning: GEMINI_API_KEY unset -- scanning disabled until configured in .env")
	}

	a, err := newApp(db, cfg, vision, templateFS)
	if err != nil {
		log.Fatalf("app: %v", err)
	}

	addr := ":" + cfg.Port
	log.Printf("ullage listening on http://localhost%s (model: %s)", addr, vision.ModelName())
	log.Fatal(http.ListenAndServe(addr, http.MaxBytesHandler(buildMux(a), maxUploadBytes)))
}
