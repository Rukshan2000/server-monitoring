package agent

import (
	"errors"
	"io/fs"
	"strings"

	"monitor/internal/wire"
)

// collectNet skips loopback, container veth pairs (they churn) and interfaces that have never
// carried traffic (idle tunnel devices), all of which would only bloat storage.
func (c *Collector) collectNet(elapsed float64) ([]wire.Iface, error) {
	dev, err := c.read("proc/net/dev")
	if err != nil {
		return nil, err
	}
	var out []wire.Iface
	cur := map[string][]uint64{}
	for _, line := range strings.Split(dev, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		name, f := strings.TrimSpace(name), strings.Fields(rest)
		if !ok || len(f) < 16 || name == "lo" || strings.HasPrefix(name, "veth") {
			continue
		}
		n := uints(f[:16])
		if n[1] == 0 && n[9] == 0 { // no packets either way
			continue
		}
		// rx: bytes packets errs drop; tx starts at column 8
		now := []uint64{n[0], n[8], n[1], n[9], n[2], n[10], n[3], n[11]}
		cur[name] = now
		i := wire.Iface{Name: name}
		if prev := c.netIO[name]; prev != nil && elapsed > 0 {
			for k, dst := range []*float64{&i.RxBytes, &i.TxBytes, &i.RxPackets, &i.TxPackets, &i.RxErrors, &i.TxErrors, &i.RxDropped, &i.TxDropped} {
				*dst = delta(now[k], prev[k]) / elapsed
			}
		}
		out = append(out, i)
	}
	c.netIO = cur
	return out, nil
}

var tcpStateNames = map[string]string{
	"01": "established", "02": "syn_sent", "03": "syn_recv", "04": "fin_wait1", "05": "fin_wait2", "06": "time_wait",
	"07": "close", "08": "close_wait", "09": "last_ack", "0A": "listen", "0B": "closing", "0C": "new_syn_recv",
}

// ponytail: reads the whole socket table; switch to sock_diag netlink if hosts with 100k+ sockets make this slow.
func (c *Collector) collectTCP() (map[string]int, error) {
	states := map[string]int{}
	for _, file := range []string{"proc/net/tcp", "proc/net/tcp6"} {
		table, err := c.read(file)
		if errors.Is(err, fs.ErrNotExist) && file == "proc/net/tcp6" {
			continue // IPv6 disabled
		} else if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(table, "\n")[1:] {
			if f := strings.Fields(line); len(f) > 3 {
				if name := tcpStateNames[f[3]]; name != "" {
					states[name]++
				}
			}
		}
	}
	return states, nil
}
