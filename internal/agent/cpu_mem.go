package agent

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"monitor/internal/wire"
)

func (c *Collector) collectCPU(out *wire.CPU) error {
	stat, err := c.read("proc/stat")
	if err != nil {
		return err
	}
	var cur []uint64
	for _, line := range strings.Split(stat, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) >= 9 && f[0] == "cpu":
			cur = uints(f[1:9]) // user nice system idle iowait irq softirq steal; guest is inside user
		case len(f) > 0 && strings.HasPrefix(f[0], "cpu"):
			out.Cores++
		}
	}
	if cur == nil {
		return errors.New("proc/stat: no cpu line")
	}
	if c.cpu != nil {
		var d [8]float64
		var total float64
		for i := range d {
			d[i] = delta(cur[i], c.cpu[i])
			total += d[i]
		}
		if total > 0 {
			pct := func(v float64) float64 { return 100 * v / total }
			out.User = pct(d[0] + d[1])
			out.System = pct(d[2] + d[5] + d[6])
			out.Idle = pct(d[3])
			out.IOWait = pct(d[4])
			out.Usage = pct(total - d[3] - d[4])
		}
	}
	c.cpu = cur

	load, err := c.read("proc/loadavg")
	if err != nil {
		return err
	}
	if f := strings.Fields(load); len(f) >= 3 {
		out.Load1, _ = strconv.ParseFloat(f[0], 64)
		out.Load5, _ = strconv.ParseFloat(f[1], 64)
		out.Load15, _ = strconv.ParseFloat(f[2], 64)
	}
	out.MHz = c.cpuMHz()
	return nil
}

// cpuMHz averages the cores; VMs and some ARM boards report nothing.
func (c *Collector) cpuMHz() float64 {
	var sum float64
	var n int
	files, _ := filepath.Glob(c.path("sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq"))
	for _, f := range files {
		rel, _ := filepath.Rel(c.root, f)
		s, err := c.read(rel)
		if khz, err2 := strconv.ParseFloat(s, 64); err == nil && err2 == nil {
			sum, n = sum+khz/1000, n+1
		}
	}
	if n == 0 {
		info, _ := c.read("proc/cpuinfo")
		for _, line := range strings.Split(info, "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "cpu MHz" {
				if mhz, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					sum, n = sum+mhz, n+1
				}
			}
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func (c *Collector) collectMemory(out *wire.Memory) error {
	info, err := c.read("proc/meminfo")
	if err != nil {
		return err
	}
	kb := map[string]uint64{}
	for _, line := range strings.Split(info, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			if f := strings.Fields(v); len(f) > 0 {
				n, _ := strconv.ParseUint(f[0], 10, 64)
				kb[k] = n * 1024
			}
		}
	}
	if kb["MemTotal"] == 0 {
		return errors.New("proc/meminfo: no MemTotal")
	}
	*out = wire.Memory{
		Total: kb["MemTotal"], Available: kb["MemAvailable"], Free: kb["MemFree"],
		Used:   kb["MemTotal"] - min(kb["MemAvailable"], kb["MemTotal"]),
		Cached: kb["Cached"], Buffers: kb["Buffers"],
		SwapTotal: kb["SwapTotal"], SwapUsed: kb["SwapTotal"] - min(kb["SwapFree"], kb["SwapTotal"]),
	}
	return nil
}
