#!/usr/bin/env bash
# One-command install of the monitoring server. Needs docker (with compose) and git.
#   curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/setup.sh | sudo DOMAIN=monitor.example.com ADMIN_EMAIL=you@example.com bash
set -euo pipefail
: "${DOMAIN:?set DOMAIN=your.domain (DNS must point here; ports 80/443 open)}"
: "${ADMIN_EMAIL:?set ADMIN_EMAIL=you@example.com}"
DIR=${DIR:-/opt/server-monitoring}
REPO=${REPO:-https://github.com/Rukshan2000/server-monitoring.git}

command -v docker >/dev/null || curl -fsSL https://get.docker.com | sh
command -v git >/dev/null || { apt-get update && apt-get install -y git; } 
command -v openssl >/dev/null || { apt-get update && apt-get install -y openssl; }

if [ -d "$DIR/.git" ]; then git -C "$DIR" pull --ff-only; else git clone --depth 1 "$REPO" "$DIR"; fi
cd "$DIR"

# Signing key (kept in $DIR/deploy/keys, git-ignored). Back it up; keep release.key safe.
GO_IMG=golang:1.27
if [ ! -f deploy/keys/release.key ]; then
	mkdir -p deploy/keys
	docker run --rm -v "$PWD":/src -w /src "$GO_IMG" go run ./cmd/release keygen deploy/keys
fi
VER=${VERSION:-1.0.$(date +%s)}
docker run --rm -v "$PWD":/src -w /src -e GOFLAGS=-buildvcs=false "$GO_IMG" bash deploy/release.sh "$VER" deploy/keys/release.key

# First run only: generate secrets. Existing .env is never overwritten (SECRET_KEY must not change).
if [ ! -f deploy/.env ]; then
	ADMIN_PASSWORD=$(openssl rand -base64 18 | tr -d '/+=')
	cat > deploy/.env <<ENV
DOMAIN=$DOMAIN
DB_PASSWORD=$(openssl rand -hex 24)
SECRET_KEY=$(openssl rand -base64 32)
ADMIN_EMAIL=$ADMIN_EMAIL
ADMIN_PASSWORD=$ADMIN_PASSWORD
ENV
	chmod 600 deploy/.env
	echo "Admin login: $ADMIN_EMAIL / $ADMIN_PASSWORD   (shown once; remove ADMIN_PASSWORD from deploy/.env afterwards)"
fi

docker compose -f deploy/compose.yaml up -d --build
echo "Done: https://$DOMAIN  (back up the db volume and $DIR/deploy/.env)"
