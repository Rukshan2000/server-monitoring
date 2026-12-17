#!/usr/bin/env bash
# One-command install of the monitoring server. Needs docker (with compose) and git.
# No domain? Leave DOMAIN out: it serves plain HTTP on this server's IP (asks which port to use). Not encrypted.
#   curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/setup.sh | sudo bash   # optional vars: DOMAIN=... ADMIN_EMAIL=... HTTP_PORT=...
set -euo pipefail
# spin "message" cmd...: runs cmd quietly with a spinner; shows its output only if it fails.
spin() {
	local msg=$1 log; shift; log=$(mktemp)
	"$@" >"$log" 2>&1 & local pid=$! i=0 f='|/-\'
	while kill -0 "$pid" 2>/dev/null; do printf '\r  %s %s ' "${f:i++%4:1}" "$msg"; sleep 0.15; done
	if wait "$pid"; then printf '\r  ✔ %s\n' "$msg"; else printf '\r  ✘ %s\n' "$msg"; cat "$log" >&2; rm -f "$log"; exit 1; fi
	rm -f "$log"
}

DIR=${DIR:-/opt/server-monitoring}
REPO=${REPO:-https://github.com/Rukshan2000/server-monitoring.git}

command -v docker >/dev/null || curl -fsSL https://get.docker.com | sh
[ -f "$DIR/deploy/compose.yaml" ] || command -v git >/dev/null || { apt-get update && apt-get install -y git; } 
command -v openssl >/dev/null || { apt-get update && apt-get install -y openssl; }

if [ -d "$DIR/.git" ]; then git -C "$DIR" pull --ff-only
elif [ ! -f "$DIR/deploy/compose.yaml" ]; then git clone --depth 1 "$REPO" "$DIR"   # else: files were copied here (rsync), use as is
fi
cd "$DIR"

# --- Ports -------------------------------------------------------------------
envval() { grep -m1 "^$1=" deploy/.env 2>/dev/null | cut -d= -f2- || true; }
busy() { ss -ltnH "sport = :$1" 2>/dev/null | grep -q .; }
choose_port() { # $1 = preset or empty; asks until the port is valid and free
	local p=${1:-} def=${1:-80}
	if busy "$def"; then def=8080; while busy "$def"; do def=$((def + 1)); done; fi
	while :; do
		if [ -z "$p" ]; then
			[ -r /dev/tty ] && { read -rp "Dashboard port [$def]: " p </dev/tty || true; }
			p=${p:-$def}
		fi
		if [[ $p =~ ^[0-9]+$ ]] && [ "$p" -ge 1 ] && [ "$p" -le 65535 ] && ! busy "$p"; then break; fi
		echo "Port '$p' is invalid or already in use." >&2
		[ -r /dev/tty ] || exit 1
		p=
	done
	echo "$p"
}
[ -n "${DOMAIN:-}" ] || DOMAIN=$(envval DOMAIN)
[ "$DOMAIN" != :80 ] || DOMAIN=
HTTP_PORT=${HTTP_PORT:-$(envval HTTP_PORT)}
WHATSAPP_TOKEN=${WHATSAPP_TOKEN:-unused} docker compose -f deploy/compose.yaml stop caddy >/dev/null 2>&1 || true   # free our own port on re-runs
echo "Ports already in use on this server: $(ss -ltnH 2>/dev/null | awk '{n=split($4,a,":"); print a[n]}' | sort -un | tr '\n' ' ')"
if [ -z "$DOMAIN" ]; then
	HTTP_PORT=$(choose_port "$HTTP_PORT")
	IP=$(curl -fsS https://api.ipify.org || hostname -I | cut -d' ' -f1)
	[ "$HTTP_PORT" = 80 ] && PUBLIC_URL=http://$IP || PUBLIC_URL=http://$IP:$HTTP_PORT
	DOMAIN=:80                       # Caddy serves plain HTTP, no certificate
	HTTPS_PUBLISH=127.0.0.1::443     # 443 not exposed, so it can't clash
else
	for p in 80 443; do busy $p && { echo "Port $p is in use; HTTPS needs 80 and 443. Free them or run without DOMAIN." >&2; exit 1; }; done
	HTTP_PORT=80 PUBLIC_URL=https://$DOMAIN HTTPS_PUBLISH=443:443
fi

# Signing key (kept in $DIR/deploy/keys, git-ignored). Back it up; keep release.key safe.
GO_IMG=golang:1.27
if [ ! -f deploy/keys/release.key ]; then
	mkdir -p deploy/keys
	spin "Generating signing key" docker run --rm -v "$PWD":/src -w /src "$GO_IMG" go run ./cmd/release keygen deploy/keys
fi
VER=${VERSION:-1.0.$(date +%s)}
spin "Building and signing agent (1-3 min)" docker run --rm -v "$PWD":/src -w /src -e GOFLAGS=-buildvcs=false "$GO_IMG" bash deploy/release.sh "$VER" deploy/keys/release.key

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
DB_PASSWORD=$(openssl rand -hex 24)
SECRET_KEY=$(openssl rand -base64 32)
ADMIN_EMAIL=$ADMIN_EMAIL
ADMIN_PASSWORD=$ADMIN_PASSWORD
ENV
	chmod 600 deploy/.env
	echo "Admin login: $ADMIN_EMAIL / $ADMIN_PASSWORD   (shown once; remove ADMIN_PASSWORD from deploy/.env afterwards)"
fi

# Network settings are refreshed on every run (port or domain may have changed).
setenv() { { grep -v "^$1=" deploy/.env || true; echo "$1=$2"; } > deploy/.env.new && mv deploy/.env.new deploy/.env && chmod 600 deploy/.env; }
grep -q "^WHATSAPP_TOKEN=" deploy/.env || setenv WHATSAPP_TOKEN "$(openssl rand -hex 24)"
setenv DOMAIN "$DOMAIN"; setenv PUBLIC_URL "$PUBLIC_URL"; setenv HTTP_PORT "$HTTP_PORT"; setenv HTTPS_PUBLISH "$HTTPS_PUBLISH"

spin "Building and starting the dashboard (2-5 min)" docker compose -f deploy/compose.yaml up -d --build
echo "Done: $PUBLIC_URL  (back up the db volume and $DIR/deploy/.env)"
