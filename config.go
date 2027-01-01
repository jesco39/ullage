package main

import (
	"bufio"
	"os"
	"strings"
)

const (
	defaultPort          = "8084"
	defaultDBPath        = "./ullage.db"
	defaultPhotoDir      = "./photos"
	defaultGeminiModel   = "gemini-3.5-flash-lite"
	defaultGeminiBaseURL = "https://generativelanguage.googleapis.com"
)

type Config struct {
	Port          string
	DBPath        string
	PhotoDir      string
	Password      string
	GeminiAPIKey  string
	GeminiModel   string
	GeminiBaseURL string
}

func loadConfig() *Config {
	loadEnvFile(".env")

	return &Config{
		Port:          getEnv("PORT", defaultPort),
		DBPath:        getEnv("ULLAGE_DB", defaultDBPath),
		PhotoDir:      getEnv("ULLAGE_PHOTO_DIR", defaultPhotoDir),
		Password:      getEnv("ULLAGE_PASSWORD", ""),
		GeminiAPIKey:  getEnv("GEMINI_API_KEY", ""),
		GeminiModel:   getEnv("GEMINI_MODEL", defaultGeminiModel),
		GeminiBaseURL: strings.TrimRight(getEnv("GEMINI_BASE_URL", defaultGeminiBaseURL), "/"),
	}
}

func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if os.Getenv(key) == "" {
			os.Setenv(key, val)
		}
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
