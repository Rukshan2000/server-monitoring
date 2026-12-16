#!/usr/bin/env bash
# Installs or removes the monitoring agent.
#   curl -fsSL @@SERVER@@/install.sh | sudo MONITOR_TOKEN=<token> bash
#   curl -fsSL @@SERVER@@/uninstall.sh | sudo bash
set -euo pipefail

main() { # wrapped so that a truncated download runs nothing
	SERVER='@@SERVER@@'
	BIN=/usr/local/bin/monitor-agent
	SHARE=/usr/local/share/monitor-agent
	CONF=/etc/monitor-agent
	DATA=/var/lib/monitor-agent
	UNITS=/etc/systemd/system

	[ "$(id -u)" = 0 ] || die "run as root"
	command -v systemctl >/dev/null || die "systemd is required"

	if [ "${1:-}" = "--uninstall" ]; then
		systemctl disable --now monitor-agent.service monitor-agent-update.timer 2>/dev/null || true
		rm -f "$UNITS"/monitor-agent.service "$UNITS"/monitor-agent-update.service "$UNITS"/monitor-agent-update.timer "$BIN"
		rm -rf "$SHARE" "$CONF" "$DATA"
		systemctl daemon-reload
		userdel monitor-agent 2>/dev/null || true
		echo "Agent removed. Delete the server in the dashboard to discard its history."
		return
	fi

	for tool in curl openssl runuser; do command -v $tool >/dev/null || die "$tool is required"; done
	case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported architecture $(uname -m)" ;;
	esac

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	# To pin the key yourself, pass PUBKEY_FILE with a copy obtained out of band.
	if [ -n "${PUBKEY_FILE:-}" ]; then
		cp "$PUBKEY_FILE" "$tmp/release.pub"
	else
		cat >"$tmp/release.pub" <<'KEY'
@@PUBKEY@@
KEY
	fi
	curl -fsS --proto '=https,http' -o "$tmp/agent" "$SERVER/download/agent-linux-$arch"
	curl -fsS --proto '=https,http' -o "$tmp/agent.sig" "$SERVER/download/agent-linux-$arch.sig"
	openssl pkeyutl -verify -pubin -inkey "$tmp/release.pub" -rawin -in "$tmp/agent" -sigfile "$tmp/agent.sig" >/dev/null ||
		die "signature verification failed; nothing was installed"

	id monitor-agent >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin monitor-agent
	install -m 0755 "$tmp/agent" "$BIN"
	install -d -m 0755 "$SHARE"
	install -m 0644 "$tmp/release.pub" "$SHARE/release.pub"
	install -d -m 0700 -o monitor-agent "$CONF" "$DATA" "$DATA/queue"

	if [ -n "${MONITOR_TOKEN:-}" ]; then
		insecure=""
		case "$SERVER" in http://*) insecure="-insecure-http" ;; esac
		MONITOR_TOKEN="$MONITOR_TOKEN" runuser -u monitor-agent -- "$BIN" enroll -server "$SERVER" $insecure
	elif [ ! -f "$CONF/config.json" ]; then
		die "set MONITOR_TOKEN to the enrollment token from the dashboard"
	fi

	cat >"$UNITS/monitor-agent.service" <<UNIT
[Unit]
Description=Server monitoring agent
Wants=network-online.target
After=network-online.target

[Service]
User=monitor-agent
# Read access to the journal, to count failed SSH logins. Only the count is sent.
SupplementaryGroups=systemd-journal
ExecStart=$BIN run
Restart=always
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=$DATA
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
MemoryMax=128M

[Install]
WantedBy=multi-user.target
UNIT
	cat >"$UNITS/monitor-agent-update.service" <<UNIT
[Unit]
Description=Update the monitoring agent

[Service]
Type=oneshot
ExecStart=$BIN update
UNIT
	cat >"$UNITS/monitor-agent-update.timer" <<UNIT
[Unit]
Description=Daily monitoring agent update check

[Timer]
OnCalendar=daily
RandomizedDelaySec=6h
Persistent=true

[Install]
WantedBy=timers.target
UNIT
	systemctl daemon-reload
	systemctl enable monitor-agent.service monitor-agent-update.timer
	systemctl restart monitor-agent.service monitor-agent-update.timer

	echo "Waiting for the first samples to reach the server..."
	sleep 25
	systemctl is-active --quiet monitor-agent.service || die "the agent is not running: journalctl -u monitor-agent"
	[ "$(find "$DATA/queue" -name '*.json' | wc -l)" -le 1 ] || die "samples are not being delivered: journalctl -u monitor-agent"
	echo "Agent installed and reporting to $SERVER."
}

die() {
	echo "monitor-agent: $*" >&2
	exit 1
}

main "$@"
