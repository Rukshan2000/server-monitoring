#!/usr/bin/env bash
# Removes the monitoring server installed by setup.sh (not the agents on monitored hosts; see README).
#   curl -fsSL https://raw.githubusercontent.com/Rukshan2000/server-monitoring/main/deploy/uninstall.sh | sudo bash
#   optional: PURGE=1 (also delete database, .env and keys, no questions)  DIR=/opt/server-monitoring
set -euo pipefail
DIR=${DIR:-/opt/server-monitoring}
[ -f "$DIR/deploy/compose.yaml" ] || { echo "Nothing installed at $DIR" >&2; exit 1; }
ask() { [ -r /dev/tty ] && { read -rp "$1 [y/N]: " a </dev/tty || true; [[ ${a:-} =~ ^[Yy] ]]; }; }

if [ "${PURGE:-}" = 1 ] || ask "Also DELETE the database, .env (SECRET_KEY) and signing keys? This cannot be undone"; then
	docker compose -f "$DIR/deploy/compose.yaml" down -v --rmi local --remove-orphans
	rm -rf "$DIR"
	echo "Removed everything, including $DIR."
else
	docker compose -f "$DIR/deploy/compose.yaml" down --remove-orphans
	echo "Stopped and removed containers. Kept the database volume and $DIR (re-run setup.sh to start again)."
fi
