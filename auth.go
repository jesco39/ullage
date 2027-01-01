package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

const (
	authCookieName      = "ullage_session"
	authSessionDuration = 30 * 24 * time.Hour
)

func createAuthSession(db *sql.DB) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	expiresAt := time.Now().Add(authSessionDuration).Format(time.RFC3339)

	if _, err := db.Exec(
		`INSERT INTO auth_sessions (token, expires_at) VALUES (?, ?)`, token, expiresAt,
	); err != nil {
		return "", err
	}
	return token, nil
}

func validAuthSession(db *sql.DB, token string) bool {
	var expiresAt string
	if err := db.QueryRow(
		`SELECT expires_at FROM auth_sessions WHERE token = ?`, token,
	).Scan(&expiresAt); err != nil {
		return false
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil || time.Now().After(exp) {
		db.Exec(`DELETE FROM auth_sessions WHERE token = ?`, token)
		return false
	}
	return true
}

func deleteAuthSession(db *sql.DB, token string) {
	db.Exec(`DELETE FROM auth_sessions WHERE token = ?`, token)
}

func cleanExpiredAuthSessions(db *sql.DB) {
	db.Exec(`DELETE FROM auth_sessions WHERE expires_at < ?`, time.Now().Format(time.RFC3339))
}

func isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setAuthCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(authSessionDuration.Seconds()),
	})
}

func clearAuthCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func getAuthToken(r *http.Request) string {
	c, err := r.Cookie(authCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func passwordMatches(given, want string) bool {
	return subtle.ConstantTimeCompare([]byte(given), []byte(want)) == 1
}

func (a *app) authEnabled() bool {
	return a.cfg.Password != ""
}

func (a *app) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authEnabled() {
			next(w, r)
			return
		}
		token := getAuthToken(r)
		if token == "" || !validAuthSession(a.db, token) {
			clearAuthCookie(w, r)
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSONError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !a.authEnabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method == http.MethodGet {
		a.render(w, "login.html", nil)
		return
	}
	if !passwordMatches(r.FormValue("password"), a.cfg.Password) {
		w.WriteHeader(http.StatusUnauthorized)
		a.render(w, "login.html", map[string]string{"Error": "Incorrect password."})
		return
	}
	token, err := createAuthSession(a.db)
	if err != nil {
		http.Error(w, "could not create session", http.StatusInternalServerError)
		return
	}
	setAuthCookie(w, r, token)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *app) handleLogout(w http.ResponseWriter, r *http.Request) {
	deleteAuthSession(a.db, getAuthToken(r))
	clearAuthCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
