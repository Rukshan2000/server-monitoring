package agent

import (
	"cmp"
	"os"
	"slices"
	"strconv"
	"strings"

	"monitor/internal/wire"
)

const (
	topProcesses = 15
	// USER_HZ is 100 on every Linux ABI this agent targets.
	ticksPerSecond = 100
)

type procKey struct {
	pid   int
	start uint64 // tells a reused PID apart
}

// collectProcesses reads only /proc/<pid>/stat: cheap, world-readable and free of command lines.
// It returns the union of the top consumers by CPU and by memory, plus the total count.
func (c *Collector) collectProcesses(elapsed float64, uptime int64) ([]wire.Process, int, error) {
	entries, err := os.ReadDir(c.path("proc"))
	if err != nil {
		return nil, 0, err
	}
	var all []wire.Process
	ticks := map[procKey]uint64{}
	pageSize := uint64(os.Getpagesize())
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := c.read("proc/" + e.Name() + "/stat")
		if err != nil {
			continue // exited meanwhile
		}
		// The name is in parentheses and may itself contain spaces or parentheses.
		open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
		if open < 0 || end < open {
			continue
		}
		f := strings.Fields(stat[end+1:]) // f[0] is field 3 (state)
		if len(f) < 22 {
			continue
		}
		n := uints(f)
		key := procKey{pid, n[19]}
		ticks[key] = n[11] + n[12] // utime + stime
		p := wire.Process{
			PID: pid, Name: stat[open+1 : end], State: f[0], RSS: n[21] * pageSize,
			UptimeSeconds: max(0, uptime-int64(n[19]/ticksPerSecond)),
		}
		if prev, ok := c.procTicks[key]; ok && elapsed > 0 {
			p.CPU = 100 * delta(ticks[key], prev) / ticksPerSecond / elapsed
		}
		all = append(all, p)
	}
	c.procTicks = ticks
	return top(all, topProcesses), len(all), nil
}

func top(all []wire.Process, n int) []wire.Process {
	var out []wire.Process
	seen := map[int]bool{}
	for _, less := range []func(a, b wire.Process) int{
		func(a, b wire.Process) int { return cmp.Compare(b.CPU, a.CPU) },
		func(a, b wire.Process) int { return cmp.Compare(b.RSS, a.RSS) },
	} {
		slices.SortStableFunc(all, less)
		for _, p := range all[:min(n, len(all))] {
			if !seen[p.PID] {
				seen[p.PID] = true
				out = append(out, p)
			}
		}
	}
	return out
}
