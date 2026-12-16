package agent

import (
	"context"
	"log/slog"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"monitor/internal/wire"
)

const maxUnits = 50

// The server chooses which units to watch, so names are checked again here: none can be
// read as an option, and no shell is involved.
var unitName = regexp.MustCompile(`^[A-Za-z0-9_@.:][A-Za-z0-9_@.:-]{0,254}$`)

// ServiceStatuses asks systemd about each unit. Hosts without systemd report nothing.
func ServiceStatuses(ctx context.Context, units []string) []wire.ServiceStatus {
	var out []wire.ServiceStatus
	boot := bootTime()
	for _, unit := range units[:min(len(units), maxUnits)] {
		if !unitName.MatchString(unit) {
			slog.Warn("ignoring invalid unit name", "unit", unit)
			continue
		}
		cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		text, err := exec.CommandContext(cmdCtx, "systemctl", "show",
			"--property=LoadState,ActiveState,SubState,NRestarts,StateChangeTimestampMonotonic", "--", unit).Output()
		cancel()
		if err != nil {
			slog.Warn("cannot read service state", "unit", unit, "err", err)
			continue
		}
		out = append(out, parseUnit(unit, string(text), boot))
	}
	return out
}

func parseUnit(unit, text string, boot int64) wire.ServiceStatus {
	kv := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = v
		}
	}
	s := wire.ServiceStatus{Unit: unit, ActiveState: kv["ActiveState"], SubState: kv["SubState"]}
	if kv["LoadState"] == "not-found" {
		s.ActiveState = "not-found"
	}
	if n, err := strconv.Atoi(kv["NRestarts"]); err == nil {
		s.RestartCount = &n
	}
	if usec, err := strconv.ParseInt(kv["StateChangeTimestampMonotonic"], 10, 64); err == nil && usec > 0 && boot > 0 {
		t := time.Unix(boot, 0).Add(time.Duration(usec) * time.Microsecond).UTC()
		s.ChangedAt = &t
	}
	return s
}

func bootTime() int64 {
	stat, _ := New().read("proc/stat")
	for _, line := range strings.Split(stat, "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}
