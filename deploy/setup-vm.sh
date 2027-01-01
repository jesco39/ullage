#!/bin/bash
# One-time VM prep for ullage. Run once on the dunnage VM:
#   ssh <vm-ip> 'bash -s' < deploy/setup-vm.sh
#
# Idempotent: safe to re-run. Never overwrites an existing .env or database.

set -euo pipefail

APP_DIR="/opt/ullage"
SERVICE_USER="ullage"

echo "==> Creating ${SERVICE_USER} user..."
if ! id "$SERVICE_USER" >/dev/null 2>&1; then
    sudo useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
fi

echo "==> Creating ${APP_DIR}/photos..."
sudo mkdir -p "${APP_DIR}/photos"

echo "==> Seeding ${APP_DIR}/.env (only if absent)..."
if [ ! -f "${APP_DIR}/.env" ]; then
    sudo tee "${APP_DIR}/.env" >/dev/null <<'ENV'
PORT=8084
ULLAGE_DB=/opt/ullage/ullage.db
ULLAGE_PHOTO_DIR=/opt/ullage/photos
# Required to protect the public deployment. Change before exposing.
ULLAGE_PASSWORD=change-me
# Required for bottle scanning.
GEMINI_API_KEY=
GEMINI_MODEL=gemini-3.5-flash-lite
ENV
    echo "    Seeded. Edit ${APP_DIR}/.env and set ULLAGE_PASSWORD and GEMINI_API_KEY before starting."
else
    echo "    Already exists, left alone."
fi

sudo chown -R "${SERVICE_USER}:${SERVICE_USER}" "$APP_DIR"
sudo chmod 600 "${APP_DIR}/.env"

echo "==> Installing systemd unit..."
sudo tee /etc/systemd/system/ullage.service >/dev/null <<'UNIT'
[Unit]
Description=ullage spirits bar inventory
After=network.target

[Service]
Type=simple
User=ullage
Group=ullage
WorkingDirectory=/opt/ullage
ExecStart=/opt/ullage/ullage
EnvironmentFile=/opt/ullage/.env
Restart=always
RestartSec=5

# The DB, photos and .env are all under WorkingDirectory; nothing else on the
# box needs to be writable.
ProtectSystem=strict
ReadWritePaths=/opt/ullage
PrivateTmp=true
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT

sudo systemctl daemon-reload
sudo systemctl enable ullage

echo "==> Adding Caddy vhost..."
CADDYFILE="/etc/caddy/Caddyfile"
if ! sudo grep -qE '^ullage\.jesco39\.com[[:space:]]*\{' "$CADDYFILE"; then
    sudo tee -a "$CADDYFILE" >/dev/null <<'CADDY'

ullage.jesco39.com {
    reverse_proxy localhost:8084

    request_body {
        max_size 32MB
    }
}
CADDY
    sudo systemctl reload caddy
    echo "    Added and reloaded Caddy."
else
    echo "    Already present, left alone."
fi

echo ""
echo "==> Setup complete. Next:"
echo "    1. Point ullage.jesco39.com at this VM's IP (A record)."
echo "    2. Edit /opt/ullage/.env -- set ULLAGE_PASSWORD and GEMINI_API_KEY."
echo "    3. Push/merge to main (GitHub Actions auto-deploy) or run ./deploy.sh ullage.jesco39.com."
