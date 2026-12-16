// Package agent collects host metrics from /proc and /sys. It needs no root privileges.
package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"monitor/internal/wire"
)

// fsStat is the part of statfs(2) the agent needs.
type fsStat struct{ blockSize, blocks, bfree, bavail, files, ffree uint64 }

// Collector keeps the previous counters needed to compute rates. Not safe for concurrent use.
type Collector struct {
	root   string // "/" in production, a fixture directory in tests
	now    func() time.Time
	statfs func(path string) (fsStat, error)

	last      time.Time
	cpu       []uint64
	diskIO    map[string][]uint64
	netIO     map[string][]uint64
	procTicks map[procKey]uint64
	stuck     map[string]chan statResult // mounts whose statfs has not returned
}

func New() *Collector {
	return &Collector{root: "/", now: time.Now, statfs: statfs}
}

func (c *Collector) path(p string) string { return filepath.Join(c.root, p) }

func (c *Collector) read(p string) (string, error) {
	b, err := os.ReadFile(c.path(p))
	return strings.TrimSpace(string(b)), err
}

// Collect returns the current sample. Rates cover the time since the previous call,
// so they are zero on the first one. A nil sample means CPU or memory could not be read;
// otherwise a non-nil error reports the sections that are missing.
func (c *Collector) Collect() (*wire.Sample, error) {
	now := c.now()
	var elapsed float64
	if !c.last.IsZero() {
		elapsed = now.Sub(c.last).Seconds()
	}
	s := &wire.Sample{TS: now.UTC()}
	if err := errors.Join(c.collectCPU(&s.CPU), c.collectMemory(&s.Memory)); err != nil {
		return nil, err
	}
	var errs []error
	note := func(what string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	var err error
	s.Disks, err = c.collectDisks(elapsed)
	note("disks", err)
	s.Net, err = c.collectNet(elapsed)
	note("network", err)
	s.TCPStates, err = c.collectTCP()
	note("tcp", err)
	s.UptimeSeconds, err = c.uptime()
	note("uptime", err)
	s.Processes, s.ProcessCount, err = c.collectProcesses(elapsed, s.UptimeSeconds)
	note("processes", err)
	c.last = now
	return s, errors.Join(errs...)
}

func (c *Collector) uptime() (int64, error) {
	s, err := c.read("proc/uptime")
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(s, " ")
	f, err := strconv.ParseFloat(first, 64)
	return int64(f), err
}

func uints(fields []string) []uint64 {
	out := make([]uint64, len(fields))
	for i, f := range fields {
		out[i], _ = strconv.ParseUint(f, 10, 64)
	}
	return out
}

// delta is zero when a counter went backwards (reset or wrap).
func delta(cur, prev uint64) float64 {
	if cur < prev {
		return 0
	}
	return float64(cur - prev)
}
