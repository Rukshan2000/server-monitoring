package agent

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"monitor/internal/wire"
)

const statfsTimeout = 2 * time.Second

var errStatfsTimeout = errors.New("statfs timed out")

type mount struct{ devno, point, fstype, source string }

// mounts lists filesystems backed by storage, one per device so bind mounts are not counted twice.
func (c *Collector) mounts() ([]mount, error) {
	info, err := c.read("proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace
	var all []mount
	for _, line := range strings.Split(info, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 5 || len(r) < 2 {
			continue
		}
		m := mount{devno: l[2], point: unescape(l[4]), fstype: r[0], source: unescape(r[1])}
		local := strings.HasPrefix(m.source, "/dev/") && m.fstype != "squashfs" && m.fstype != "iso9660"
		remote := slices.Contains([]string{"nfs", "nfs4", "cifs", "zfs"}, m.fstype)
		if local || remote || m.point == "/" {
			all = append(all, m)
		}
	}
	slices.SortStableFunc(all, func(a, b mount) int { return len(a.point) - len(b.point) })
	seen := map[string]bool{}
	return slices.DeleteFunc(all, func(m mount) bool {
		dup := seen[m.devno]
		seen[m.devno] = true
		return dup
	}), nil
}

type statResult struct {
	st  fsStat
	err error
}

// statMount gives up after statfsTimeout: statfs on a dead network share blocks indefinitely.
// A stuck call is waited on again later, never duplicated.
func (c *Collector) statMount(point string) (fsStat, error) {
	ch := c.stuck[point]
	if ch == nil {
		ch = make(chan statResult, 1)
		go func(statfs func(string) (fsStat, error), path string) {
			st, err := statfs(path)
			ch <- statResult{st, err}
		}(c.statfs, c.path(point))
	}
	if c.stuck[point] != nil && len(ch) == 0 { // still stuck: do not wait again
		return fsStat{}, errStatfsTimeout
	}
	select {
	case r := <-ch:
		delete(c.stuck, point)
		return r.st, r.err
	case <-time.After(statfsTimeout):
		if c.stuck == nil {
			c.stuck = map[string]chan statResult{}
		}
		c.stuck[point] = ch
		return fsStat{}, errStatfsTimeout
	}
}

func (c *Collector) collectDisks(elapsed float64) ([]wire.Disk, error) {
	mounts, err := c.mounts()
	if err != nil {
		return nil, err
	}
	stats, err := c.read("proc/diskstats")
	if err != nil {
		return nil, err
	}
	byDevno, byName, cur := map[string]string{}, map[string]bool{}, map[string][]uint64{}
	for _, line := range strings.Split(stats, "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		byDevno[f[0]+":"+f[1]], byName[f[2]] = f[2], true
		n := uints(f[3:14])
		cur[f[2]] = []uint64{n[0], n[2], n[4], n[6], n[9]} // reads, sectors read, writes, sectors written, ms busy
	}

	var out []wire.Disk
	var errs []error
	for _, m := range mounts {
		st, err := c.statMount(m.point)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", strconv.Quote(m.point), err))
			continue
		}
		if st.blocks == 0 {
			continue
		}
		d := wire.Disk{
			Mount: m.point, Device: m.source, FSType: m.fstype,
			Total: st.blocks * st.blockSize, Used: (st.blocks - st.bfree) * st.blockSize, Free: st.bavail * st.blockSize,
			InodesTotal: st.files, InodesUsed: st.files - min(st.ffree, st.files),
		}
		name := byDevno[m.devno]
		if name == "" && byName[filepath.Base(m.source)] { // btrfs reports an anonymous device number
			name = filepath.Base(m.source)
		}
		if now, prev := cur[name], c.diskIO[name]; prev != nil && now != nil && elapsed > 0 {
			rate := func(i int) float64 { return delta(now[i], prev[i]) / elapsed }
			// diskstats sectors are 512 bytes regardless of the hardware sector size.
			d.ReadOps, d.ReadBytes, d.WriteOps, d.WriteBytes = rate(0), rate(1)*512, rate(2), rate(3)*512
			d.IOUtil = min(100, rate(4)/10) // ms busy per second to percent
		}
		out = append(out, d)
	}
	c.diskIO = cur
	return out, errors.Join(errs...)
}
