package main

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

type mockEstimator struct {
	enabled bool
	single  *BottleEstimate
	shelf   []BottleEstimate
}

func (m *mockEstimator) Enabled() bool     { return m.enabled }
func (m *mockEstimator) ModelName() string { return "mock-gemini" }
func (m *mockEstimator) EstimateSingle(_ context.Context, _ []byte, _ string, _ []SKU) (*BottleEstimate, string, error) {
	return m.single, `{"mock":"single"}`, nil
}
func (m *mockEstimator) EstimateShelf(_ context.Context, _ []byte, _ string, _ []SKU) ([]BottleEstimate, string, error) {
	return m.shelf, `{"mock":"shelf"}`, nil
}

func newTestServer(t *testing.T, est VisionEstimator) (*app, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	db, err := initDB(filepath.Join(dir, "ullage.db"))
	if err != nil {
		t.Fatalf("initDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := &Config{
		Port:     "0",
		DBPath:   filepath.Join(dir, "ullage.db"),
		PhotoDir: filepath.Join(dir, "photos"),
	}
	a, err := newApp(db, cfg, est, templateFS)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	srv := httptest.NewServer(buildMux(a))
	t.Cleanup(srv.Close)
	return a, srv
}

func uploadMultipartPhoto(t *testing.T, url, mode, sessionID, replaceCountID string) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("mode", mode)
	if sessionID != "" {
		mw.WriteField("session_id", sessionID)
	}
	if replaceCountID != "" {
		mw.WriteField("replace_count_id", replaceCountID)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="photo"; filename="bottle.jpg"`)
	h.Set("Content-Type", "image/jpeg")
	fw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	// Minimal JPEG header bytes.
	fw.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'})
	mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	return resp
}

func TestHandlersEndToEndAndSecurity(t *testing.T) {
	est := &mockEstimator{
		enabled: true,
		single: &BottleEstimate{
			SKUCode:      "BRB-WT101",
			DetectedName: "Wild Turkey 101",
			Brand:        "Wild Turkey",
			Category:     "Bourbon",
			SizeML:       750,
			FillTenths:   0.6,
			Confidence:   "high",
			VisualCue:    "mid shoulder",
		},
		shelf: []BottleEstimate{
			{SKUCode: "BRB-WT101", DetectedName: "Wild Turkey 101", FillTenths: 0.6, Confidence: "high", PositionIndex: 1},
			{DetectedName: "Mystery Rum", Brand: "Mystery", Category: "Rum", SizeML: 750, FillTenths: 0.4, Confidence: "low", NeedsSingleShot: true, PositionIndex: 2},
		},
	}

	a, srv := newTestServer(t, est)
	if _, err := upsertSKU(a.db, SKU{SKUCode: "BRB-WT101", Name: "Wild Turkey 101", Category: "Bourbon", SizeML: 750}); err != nil {
		t.Fatalf("upsertSKU: %v", err)
	}

	// GET scan page renders cleanly.
	resp, err := http.Get(srv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// POST shelf scan.
	resp = uploadMultipartPhoto(t, srv.URL+"/api/scan", "shelf", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/scan shelf status=%d", resp.StatusCode)
	}
	var shelfRes struct {
		SessionID int64              `json:"session_id"`
		PhotoURL  string             `json:"photo_url"`
		Counts    []scanCountPayload `json:"counts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&shelfRes); err != nil {
		t.Fatalf("decode shelfRes: %v", err)
	}
	resp.Body.Close()
	if len(shelfRes.Counts) != 2 {
		t.Fatalf("expected 2 shelf counts, got %d", len(shelfRes.Counts))
	}
	if shelfRes.Counts[0].MatchedSKUID == nil || shelfRes.Counts[1].MatchedSKUID != nil {
		t.Fatalf("unexpected sku matching in shelf scan: %+v", shelfRes.Counts)
	}

	// Saved photo is served cleanly.
	photoResp, err := http.Get(srv.URL + shelfRes.PhotoURL)
	if err != nil || photoResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s failed: %v", shelfRes.PhotoURL, err)
	}
	photoResp.Body.Close()

	// Path traversal rejected.
	travResp, err := http.Get(srv.URL + "/photos/..%2F..%2Fetc%2Fpasswd")
	if err != nil {
		t.Fatalf("GET traversal: %v", err)
	}
	travResp.Body.Close()
	if travResp.StatusCode != http.StatusBadRequest && travResp.StatusCode != http.StatusNotFound && travResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected traversal rejection, got %d", travResp.StatusCode)
	}

	// Confirm first shelf count as-is.
	confirmBody := `{"sku_id":1,"final_value":0.6}`
	cResp, err := http.Post(srv.URL+"/api/counts/"+itoa(shelfRes.Counts[0].ID)+"/confirm", "application/json", strings.NewReader(confirmBody))
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("confirm shelf[0]: %v", err)
	}
	cResp.Body.Close()

	// Retake second shelf count as single bottle and quick-add SKU.
	retakeResp := uploadMultipartPhoto(t, srv.URL+"/api/scan", "single", itoa(shelfRes.SessionID), itoa(shelfRes.Counts[1].ID))
	if retakeResp.StatusCode != http.StatusOK {
		t.Fatalf("retake scan status=%d", retakeResp.StatusCode)
	}
	var singleRes struct {
		Counts []scanCountPayload `json:"counts"`
	}
	json.NewDecoder(retakeResp.Body).Decode(&singleRes)
	retakeResp.Body.Close()

	quickConfirm := map[string]any{
		"create_sku":       true,
		"name":             "Mystery Aged Rum",
		"brand":            "Mystery",
		"category":         "Rum",
		"size_ml":          750,
		"final_value":      0.8,
		"replace_count_id": shelfRes.Counts[1].ID,
	}
	qcBytes, _ := json.Marshal(quickConfirm)
	qcResp, err := http.Post(srv.URL+"/api/counts/"+itoa(singleRes.Counts[0].ID)+"/confirm", "application/json", bytes.NewReader(qcBytes))
	if err != nil || qcResp.StatusCode != http.StatusOK {
		t.Fatalf("quick confirm status=%v err=%v", qcResp, err)
	}
	var qcOut struct {
		OK                    bool `json:"ok"`
		WasOverridden         bool `json:"was_overridden"`
		SessionConfirmedCount int  `json:"session_confirmed_count"`
		CreatedSKU            *SKU `json:"created_sku"`
	}
	json.NewDecoder(qcResp.Body).Decode(&qcOut)
	qcResp.Body.Close()
	if !qcOut.OK || !qcOut.WasOverridden || qcOut.CreatedSKU == nil || qcOut.SessionConfirmedCount != 2 {
		t.Fatalf("unexpected quickConfirm response: %+v", qcOut)
	}

	// Verify CSV export & accuracy page & session detail page.
	for _, path := range []string{
		"/catalog",
		"/sessions",
		"/sessions/" + itoa(shelfRes.SessionID),
		"/accuracy",
		"/sessions/" + itoa(shelfRes.SessionID) + "/export.csv",
		"/sessions/" + itoa(shelfRes.SessionID) + "/benchmark.csv",
		"/catalog/template.csv",
	} {
		r, err := http.Get(srv.URL + path)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: status=%v err=%v", path, r, err)
		}
		r.Body.Close()
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestAuthMiddleware(t *testing.T) {
	// Auth disabled when Password is empty.
	_, openSrv := newTestServer(t, &mockEstimator{enabled: false})
	resp, err := http.Get(openSrv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with auth disabled, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Auth enabled when Password is set.
	a, srv := newTestServer(t, &mockEstimator{enabled: false})
	a.cfg.Password = "topsecret"

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Unauthenticated page redirects to /login.
	resp, err = noRedirect.Get(srv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("expected 303 -> /login, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Unauthenticated API returns 401 JSON.
	resp, err = noRedirect.Post(srv.URL+"/api/scan", "multipart/form-data", nil)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/scan, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// /login and /static/ remain public.
	for _, path := range []string{"/login", "/static/style.css"} {
		resp, err = noRedirect.Get(srv.URL + path)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got resp=%v err=%v", path, resp, err)
		}
		resp.Body.Close()
	}

	// HEAD /login returns 200 OK without triggering password check.
	resp, err = noRedirect.Head(srv.URL + "/login")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for HEAD /login, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Wrong password returns 401.
	resp, err = noRedirect.PostForm(srv.URL+"/login", url.Values{"password": {"wrong"}})
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Right password sets cookie and redirects to /.
	jar, _ := cookiejar.New(nil)
	authed := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err = authed.PostForm(srv.URL+"/login", url.Values{"password": {"topsecret"}})
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("expected 303 -> / on valid login, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	parsedURL, _ := url.Parse(srv.URL)
	var foundCookie bool
	for _, c := range jar.Cookies(parsedURL) {
		if c.Name == authCookieName && c.Value != "" {
			foundCookie = true
		}
	}
	if !foundCookie {
		t.Fatalf("expected %s cookie to be set", authCookieName)
	}

	// Authenticated request succeeds.
	resp, err = authed.Get(srv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 when authenticated, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Logout clears session and subsequent GET / redirects to /login.
	resp, err = authed.Post(srv.URL+"/logout", "", nil)
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("expected 303 -> /login on logout, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = authed.Get(srv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("expected 303 -> /login after logout, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()
}
