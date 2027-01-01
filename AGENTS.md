# AGENTS.md

Guidance for AI agents working in the **ullage** repo.

## What this is

A Go stdlib + SQLite mobile-first web app for spirits bar inventory. Snaps photos of bottles (single-bottle or shelf mode), uses Google Gemini (`gemini-3.5-flash-lite`) structured JSON output to match bottles against a known SKU catalog and estimate remaining spirit volume in **tenths (`0.0`–`1.0`)**, and provides a fast slider override.

Planned deployment target is the `dunnage` GCP VM (`us-central1-a`, project `jesco39-com`) behind Caddy at `https://ullage.jesco39.com`.

Port **8084** (8080 guest-stay, 8081 cask, 8082 whisky, 8083 snug/nhl-stats).

## Run

```bash
cp .env.example .env   # set GEMINI_API_KEY
go run .
```

## Architecture

| File | Purpose |
|------|---------|
| **main.go** | Entry point, `//go:embed` for `templates/*` and `static/*`, HTTP route registration |
| **config.go** | Loads `.env` and defaults (`PORT`, `ULLAGE_DB`, `ULLAGE_PHOTO_DIR`, `ULLAGE_PASSWORD`, `GEMINI_API_KEY`, `GEMINI_MODEL`, `GEMINI_BASE_URL`) |
| **auth.go** | Optional single-user password login (`ULLAGE_PASSWORD`); disabled when unset for local LAN dev, enforced with SQLite `auth_sessions` and `HttpOnly`/`SameSite=Lax` cookie (`Secure` over HTTPS) when set |
| **models.go** | Domain structs and tenthing helpers (`snapToTenths`, `normalizeConfidence`) |
| **db.go** | Pure-Go SQLite (`modernc.org/sqlite`) schema, CRUD, transactional confirm/replace, summary aggregation, and accuracy statistics |
| **vision.go** | Provider-agnostic `VisionEstimator` interface, `GeminiEstimator` REST adapter (structured JSON via `responseSchema`), prompts, and `matchCatalogSKU` |
| **csv.go** | Header-driven catalog CSV import, sample template export, session inventory CSV export, and benchmark CSV export |
| **handlers.go** | HTML page handlers and JSON scan/confirm/discard API endpoints |
| **templates/** | Mobile-first HTML templates (`scan`, `catalog`, `sessions`, `session_detail`, `accuracy`) |
| **static/** | Dark amber bar-friendly CSS and vanilla JS (canvas resize, vertical tenthing gauge, shelf-to-single retake flow) |

## Routes

- `GET|POST /login`, `POST /logout` — Optional password login (active when `ULLAGE_PASSWORD` is set)
- `GET /` — Scan page (active session via `?session={id}`)
- `POST /api/scan` — Upload bottle/shelf photo, run vision estimation, store `scan` + `pending` `counts`
- `POST /api/counts/{id}/confirm` — Confirm fill value (optional quick-add SKU & `replace_count_id` for shelf retake)
- `POST /api/counts/{id}/discard` — Mark count replaced
- `GET /photos/{filename}` — Serve saved photos with strict filename allowlist
- `GET /catalog`, `POST /catalog/add`, `POST /catalog/import`, `POST /catalog/{id}/delete`, `GET /catalog/template.csv`
- `GET /sessions`, `POST /sessions`, `GET /sessions/{id}`, `GET /sessions/{id}/export.csv`, `GET /sessions/{id}/benchmark.csv`
- `GET /accuracy` — Benchmark stats (optional `?session={id}`)

## Design Notes & Gotchas

- **Zero live API calls in tests.** `vision_test.go` exercises `GeminiEstimator` against `httptest.NewServer`, and `handlers_test.go` uses an in-memory `mockEstimator`. Keep `go test ./...` completely offline.
- **Gemini REST schema casing.** Raw REST requires uppercase OpenAPI types (`OBJECT`, `ARRAY`, `STRING`, `NUMBER`, `INTEGER`, `BOOLEAN`) and `x-goog-api-key` header.
- **Phone capture over local HTTP.** Uses `<input type="file" accept="image/*" capture="environment">` instead of `getUserMedia`, which works on phones over LAN HTTP without HTTPS.
- **Nullable columns.** `counts.sku_id`, `counts.scan_id`, `counts.confirmed_at`, and `sessions.completed_at` are nullable — scan them with `sql.NullInt64`/`sql.NullString`.
- **Single-shot shelf fallback.** Confirming a retake passes `replace_count_id`, which atomically marks the original shelf count `status = 'replaced'` so inventory summaries and accuracy metrics never double-count.

## Testing

```bash
go test ./...
```

## Deploy

### Automatic deploy (GitHub Actions + GCP OIDC)

Merging to `main` automatically deploys `ullage` to `dunnage` via the `deploy` job in `.github/workflows/ci.yml` once `build` passes (`gofmt`, `go build`, `go vet`, `go test`, `govulncheck`). It can also be triggered manually via `workflow_dispatch` on `main`.

- **Authentication:** GCP Workload Identity Federation (OIDC) — **zero GitHub secrets**. Reuses the owner-scoped `github-actions` pool/provider; `ullage-deployer@jesco39-com.iam.gserviceaccount.com` is restricted to `jesco39/ullage:refs/heads/main`.
- **Binary:** Cross-compiles `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o ullage-linux .` (templates and static files are embedded via `//go:embed`), atomically installs to `/opt/ullage/ullage`, restarts `ullage`, and health-checks `https://ullage.jesco39.com/`.
- **One-time setup:**
  1. Add a DNS A record for `ullage.jesco39.com` pointing to `dunnage`'s external IP.
  2. Run `bash deploy/setup-oidc.sh` locally (idempotent).
  3. Run `ssh <vm-ip> 'bash -s' < deploy/setup-vm.sh` (idempotent; creates `ullage` user, `/opt/ullage/photos`, seeds `.env` only if absent, installs hardened systemd unit and Caddy vhost).
  4. Edit `/opt/ullage/.env` on `dunnage` to set `ULLAGE_PASSWORD` and `GEMINI_API_KEY`.

### Manual deploy (fallback)

```bash
./deploy.sh https://ullage.jesco39.com
```
