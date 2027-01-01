#!/bin/bash
# Manual fallback deploy for ullage to the GCP Compute Engine VM (dunnage).
# Usage: ./deploy.sh <host-or-url> [ssh-user]
#
# Examples:
#   ./deploy.sh https://ullage.jesco39.com
#   ./deploy.sh ullage.jesco39.com
#   ./deploy.sh 34.56.78.90
#
# Templates and static files are embedded in the binary, so only the binary
# ships. The database, photos and .env live on the VM and are never touched.

set -euo pipefail

RAW_TARGET="${1:?Usage: ./deploy.sh <host-or-url> [ssh-user]}"
REMOTE_USER="${2:-jesco}"
APP_DIR="/opt/ullage"

HOST=$(echo "$RAW_TARGET" | sed -E 's#^[a-z]+://##; s#/.*$##')

if [[ "$HOST" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    REMOTE_HOST="$HOST"
else
    REMOTE_HOST=$(dig +short "$HOST" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | tail -n1)
    if [ -z "$REMOTE_HOST" ]; then
        echo "Could not resolve $HOST to an IP" >&2
        exit 1
    fi
    echo "==> Resolved $HOST -> $REMOTE_HOST"
fi

REMOTE="$REMOTE_USER@$REMOTE_HOST"

GCE_KEY="$HOME/.ssh/google_compute_engine"
if [ -f "$GCE_KEY" ]; then
    ssh-add "$GCE_KEY" >/dev/null 2>&1 || true
fi

cd "$(dirname "$0")"

echo "==> Running tests..."
go test ./...

echo "==> Cross-compiling for Linux amd64..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o ullage-linux .

echo "==> Uploading binary to ${REMOTE}:${APP_DIR}..."
scp ullage-linux "${REMOTE}:/tmp/ullage-linux"
ssh "$REMOTE" "sudo install -o ullage -g ullage -m 0755 /tmp/ullage-linux ${APP_DIR}/ullage.new && \
    sudo mv -f ${APP_DIR}/ullage.new ${APP_DIR}/ullage && \
    rm -f /tmp/ullage-linux"
rm -f ullage-linux

echo "==> Restarting ullage service..."
ssh "$REMOTE" "sudo systemctl restart ullage && sudo systemctl is-active --quiet ullage"

echo "==> Service status:"
ssh "$REMOTE" "sudo systemctl status ullage --no-pager" || true

echo ""
echo "==> Deploy complete! https://${HOST}"
