#!/usr/bin/env bash
# One-command install of the monitoring server. Needs docker (with compose) and git.
# No domain? Leave DOMAIN out: it serves plain HTTP on this server's IP (optionally HTTP_PORT=8080). Not encrypted.
#   curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/setup.sh | sudo bash   # optional vars: DOMAIN=... ADMIN_EMAIL=... HTTP_PORT=...
set -euo pipefail
HTTP_PORT=${HTTP_PORT:-80}
if [ -z "${DOMAIN:-}" ]; then
	IP=$(curl -fsS https://api.ipify.org || hostname -I | cut -d' ' -f1)
	[ "$HTTP_PORT" = 80 ] && PUBLIC_URL=http://$IP || PUBLIC_URL=http://$IP:$HTTP_PORT
	DOMAIN=:80   # Caddy serves plain HTTP, no certificate
else
	PUBLIC_URL=https://$DOMAIN
fi
DIR=${DIR:-/opt/server-monitoring}
REPO=${REPO:-https://github.com/Rukshan2000/server-monitoring.git}

command -v docker >/dev/null || curl -fsSL https://get.docker.com | sh
[ -f "$DIR/deploy/compose.yaml" ] || command -v git >/dev/null || { apt-get update && apt-get install -y git; } 
command -v openssl >/dev/null || { apt-get update && apt-get install -y openssl; }

if [ -d "$DIR/.git" ]; then git -C "$DIR" pull --ff-only
elif [ ! -f "$DIR/deploy/compose.yaml" ]; then git clone --depth 1 "$REPO" "$DIR"   # else: files were copied here (rsync), use as is
fi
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
	# Ask on the terminal (works even when piped from curl); blank keeps the default / a random password.
	if [ -r /dev/tty ]; then
		[ -n "${ADMIN_EMAIL:-}" ] || { read -rp "Admin email [admin@example.com]: " ADMIN_EMAIL </dev/tty || true; }
		if [ -z "${ADMIN_PASSWORD:-}" ]; then
			while :; do
				read -rsp "Admin password (12+ chars, blank = generate): " ADMIN_PASSWORD </dev/tty || true; echo
				[ -z "$ADMIN_PASSWORD" ] || [ ${#ADMIN_PASSWORD} -ge 12 ] && break
				echo "Too short (${#ADMIN_PASSWORD} chars); need 12+. Try again." >&2
			done
		fi
	fi
	ADMIN_EMAIL=${ADMIN_EMAIL:-admin@example.com}
	ADMIN_PASSWORD=${ADMIN_PASSWORD:-$(openssl rand -base64 18 | tr -d '/+=')}
	cat > deploy/.env <<ENV
DOMAIN=$DOMAIN
PUBLIC_URL=$PUBLIC_URL
HTTP_PORT=$HTTP_PORT
DB_PASSWORD=$(openssl rand -hex 24)
SECRET_KEY=$(openssl rand -base64 32)
ADMIN_EMAIL=$ADMIN_EMAIL
ADMIN_PASSWORD=$ADMIN_PASSWORD
ENV
	chmod 600 deploy/.env
	echo "Admin login: $ADMIN_EMAIL / $ADMIN_PASSWORD   (shown once; remove ADMIN_PASSWORD from deploy/.env afterwards)"
fi

docker compose -f deploy/compose.yaml up -d --build
echo "Done: $PUBLIC_URL  (back up the db volume and $DIR/deploy/.env)"
