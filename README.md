# ullage

Mobile-first Go + SQLite web app for spirits bar inventory. Takes photos of bottles (single-bottle or full shelf), uses Gemini multimodal structured JSON output to match bottles against a known SKU catalog and estimate remaining spirit volume in **tenths (`0.0`–`1.0`)**, and provides a fast touch slider override.

Every confirmed scan records `(photo, sku, ai_estimate, final_value)` to build an automatic accuracy benchmark against your collection.

## Quick Start

```bash
cp .env.example .env
# Edit .env and set GEMINI_API_KEY
go run .
```

The server listens on `http://localhost:8084`.

### Testing on a Phone over Local Wi-Fi

Find your computer's LAN IP (for example `192.168.1.42`) and open `http://<your-lan-ip>:8084` on your phone. Capture uses `<input type="file" accept="image/*" capture="environment">`, which opens the native camera on iOS and Android over plain HTTP without requiring HTTPS.

## Catalog CSV Import

Upload a CSV on `/catalog` (or download a starter template at `/catalog/template.csv`). Headers are matched case-insensitively and in any order:

- `sku_code` (`sku`, `code`) — optional; auto-generated from `name` if blank
- `name` (`bottle`, `bottle_name`, `product`, `spirit`) — required
- `brand` (`distillery`, `producer`)
- `category` (`type`, `spirit_type`)
- `size_ml` (`size`) — accepts `750`, `750ml`, `1L`, `1.75L`, `700ml`, etc.
- `is_opaque` (`opaque`) — `true`/`false`/`1`/`0`/`yes`/`no`
- `geometry_notes` (`notes`, `shape`)
- `upc` (`barcode`)

Re-importing the same CSV updates existing SKUs by `sku_code` without duplicating rows.

## Exports

From any session on `/sessions/{id}`:

- **Inventory CSV** (`/sessions/{id}/export.csv`) — aggregated remaining volume per SKU ready to paste into a spreadsheet.
- **Benchmark CSV** (`/sessions/{id}/benchmark.csv`) — per-scan comparison of AI estimate vs. confirmed value, error, confidence, latency, and visual cue.

## Testing

```bash
go test ./...
```

All tests run fully offline with no live Gemini API calls (using `httptest.NewServer` and an in-memory mock estimator).

## Deployment

Merging to `main` automatically deploys `ullage` to `dunnage` via `.github/workflows/ci.yml` using GitHub Actions + GCP Workload Identity Federation (OIDC).

One-time setup:
1. Point a DNS A record for `ullage.jesco39.com` at `dunnage`.
2. Run `bash deploy/setup-oidc.sh` locally to create `ullage-deployer` and bind it to `jesco39/ullage:refs/heads/main`.
3. Run `ssh <vm-ip> 'bash -s' < deploy/setup-vm.sh` to create the `ullage` user, `/opt/ullage`, systemd unit, and Caddy vhost.
4. Edit `/opt/ullage/.env` on the VM and set `ULLAGE_PASSWORD` and `GEMINI_API_KEY`.

Manual fallback: `./deploy.sh https://ullage.jesco39.com`.
