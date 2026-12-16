package agent

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// procStat builds a /proc/<pid>/stat line.
func procStat(pid, name, utime, start, rssPages string) string {
	return pid + " (" + name + ") S 1 1 1 0 -1 0 0 0 0 0 " + utime + " 0 0 0 20 0 1 0 " + start + " 1000 " + rssPages + " 0 0\n"
}

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.001 {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

const header = "Inter-|   Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n"

func fixture(t *testing.T) (*Collector, string, *time.Time) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"proc/stat":      "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1\nbtime 1700000000\n",
		"proc/loadavg":   "0.50 1.25 2.00 1/200 999\n",
		"proc/uptime":    "1000.55 900.00\n",
		"proc/meminfo":   "MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\nBuffers: 50 kB\nCached: 200 kB\nSwapTotal: 500 kB\nSwapFree: 300 kB\n",
		"proc/cpuinfo":   "model name\t: Test CPU\ncpu MHz\t\t: 2000.000\ncpu MHz\t\t: 3000.000\nflags\t\t: fpu hypervisor\n",
		"etc/os-release": "NAME=Test\nPRETTY_NAME=\"Test Linux 1\"\n",
		"proc/self/mountinfo": "20 1 8:1 / / rw shared:1 - ext4 /dev/sda1 rw\n" +
			"21 20 8:1 /sub /bind rw - ext4 /dev/sda1 rw\n" +
			"22 20 0:5 / /proc rw - proc proc rw\n" +
			"23 20 7:0 / /snap/x ro - squashfs /dev/loop0 ro\n" +
			"24 20 8:2 / /my\\040data rw - xfs /dev/sda2 rw\n",
		"proc/diskstats": "8 1 sda1 10 0 100 0 20 0 200 0 0 1000 0\n8 2 sda2 0 0 0 0 0 0 0 0 0 0 0\n",
		"proc/net/dev":   header + "lo: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\neth0: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0\nveth1: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\ntunl0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n",
		"proc/net/tcp":   "header\n 0: a b 0A x\n 1: a b 01 x\n 2: a b 01 x\n",
		"proc/42/stat":   procStat("42", "weird ) name", "100", "50000", "10"),
	})
	now := time.Unix(1_700_001_000, 0)
	c := &Collector{root: root, now: func() time.Time { return now }, statfs: func(string) (fsStat, error) {
		return fsStat{blockSize: 4096, blocks: 100, bfree: 40, bavail: 30, files: 1000, ffree: 900}, nil
	}}
	return c, root, &now
}

func TestCollect(t *testing.T) {
	c, root, now := fixture(t)
	first, err := c.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if first.CPU.Usage != 0 || first.Net[0].RxBytes != 0 {
		t.Fatal("first sample must have no rates")
	}

	*now = now.Add(10 * time.Second)
	write(t, root, map[string]string{
		"proc/stat":      "cpu  300 0 200 1100 300 50 50 0 0 0\ncpu0 1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1\n",
		"proc/diskstats": "8 1 sda1 110 0 2100 0 70 0 1200 0 0 6000 0\n8 2 sda2 0 0 0 0 0 0 0 0 0 0 0\n",
		"proc/net/dev":   header + "eth0: 11000 110 5 0 0 0 0 0 7000 20 0 10 0 0 0 0\n",
		"proc/42/stat":   procStat("42", "weird ) name", "600", "50000", "10"),
	})
	s, err := c.Collect()
	if err != nil {
		t.Fatal(err)
	}

	// cpu deltas: user 200, system 100+50+50, idle 400, iowait 200; total 1000
	near(t, "cpu.usage", s.CPU.Usage, 40)
	near(t, "cpu.user", s.CPU.User, 20)
	near(t, "cpu.system", s.CPU.System, 20)
	near(t, "cpu.idle", s.CPU.Idle, 40)
	near(t, "cpu.iowait", s.CPU.IOWait, 20)
	near(t, "cpu.mhz", s.CPU.MHz, 2500)
	near(t, "load5", s.CPU.Load5, 1.25)
	if s.CPU.Cores != 2 {
		t.Error("cores", s.CPU.Cores)
	}

	if m := s.Memory; m.Used != 600*1024 || m.Available != 400*1024 || m.SwapUsed != 200*1024 || m.Cached != 200*1024 || m.Buffers != 50*1024 {
		t.Errorf("memory %+v", m)
	}

	// bind mount, pseudo and squashfs filesystems are excluded; escapes are decoded
	if len(s.Disks) != 2 || s.Disks[0].Mount != "/" || s.Disks[1].Mount != "/my data" {
		t.Fatalf("disks %+v", s.Disks)
	}
	d := s.Disks[0]
	if d.Total != 409600 || d.Used != 245760 || d.Free != 122880 || d.InodesUsed != 100 {
		t.Errorf("capacity %+v", d)
	}
	near(t, "read_ops", d.ReadOps, 10)
	near(t, "read_bytes", d.ReadBytes, 200*512)
	near(t, "write_ops", d.WriteOps, 5)
	near(t, "write_bytes", d.WriteBytes, 100*512)
	near(t, "io_util", d.IOUtil, 50)

	if len(s.Net) != 1 || s.Net[0].Name != "eth0" {
		t.Fatalf("net %+v", s.Net)
	}
	near(t, "rx_bytes", s.Net[0].RxBytes, 1000)
	near(t, "tx_bytes", s.Net[0].TxBytes, 500)
	near(t, "rx_packets", s.Net[0].RxPackets, 10)
	near(t, "rx_errors", s.Net[0].RxErrors, 0.5)
	near(t, "tx_dropped", s.Net[0].TxDropped, 1)

	if s.TCPStates["listen"] != 1 || s.TCPStates["established"] != 2 {
		t.Error("tcp", s.TCPStates)
	}
	if s.ProcessCount != 1 || len(s.Processes) != 1 || s.Processes[0].Name != "weird ) name" || s.Processes[0].UptimeSeconds != 500 {
		t.Fatalf("processes %+v", s.Processes)
	}
	near(t, "process cpu", s.Processes[0].CPU, 50)

	info := c.SystemInfo()
	if info.OS != "Test Linux 1" || info.CPUModel != "Test CPU" || info.Virtualization != "virtual machine" || info.MemoryTotal != 1000*1024 {
		t.Errorf("info %+v", info)
	}
}

func TestMissingSections(t *testing.T) {
	c, root, _ := fixture(t)
	os.Remove(filepath.Join(root, "proc/net/dev"))
	if s, err := c.Collect(); s == nil || err == nil || !strings.Contains(err.Error(), "network") {
		t.Fatalf("want partial sample and error, got %v, %v", s, err)
	}
	os.Remove(filepath.Join(root, "proc/meminfo"))
	if s, err := c.Collect(); s != nil || err == nil {
		t.Fatal("must not report zeros when memory is unreadable")
	}
}

func TestHungFilesystem(t *testing.T) {
	c, _, _ := fixture(t)
	release := make(chan struct{})
	calls := make(chan struct{}, 10)
	c.statfs = func(string) (fsStat, error) {
		calls <- struct{}{}
		<-release
		return fsStat{blockSize: 1, blocks: 1}, nil
	}
	for range 2 {
		if _, err := c.statMount("/"); err == nil {
			t.Fatal("want timeout")
		}
	}
	if len(calls) != 1 {
		t.Fatalf("statfs started %d times, want 1", len(calls))
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	if _, err := c.statMount("/"); err != nil {
		t.Fatal("recovered mount:", err)
	}
}

// TestLive runs against the real kernel.
func TestLive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux")
	}
	c := New()
	if _, err := c.Collect(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	s, err := c.Collect()
	if err != nil {
		t.Fatal(err)
	}
	info := c.SystemInfo()
	t.Logf("info: %+v", info)
	t.Logf("cpu: %+v", s.CPU)
	if s.CPU.Cores < 1 || s.Memory.Total == 0 || len(s.Disks) == 0 || s.Disks[0].Total == 0 ||
		len(s.Net) == 0 || s.ProcessCount == 0 || s.UptimeSeconds == 0 || info.Kernel == "" || info.OS == "" || info.BootTime == 0 {
		t.Fatalf("incomplete sample: %+v", s)
	}
	near(t, "cpu parts", s.CPU.Idle+s.CPU.IOWait+s.CPU.Usage, 100)
}
