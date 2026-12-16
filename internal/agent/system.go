package agent

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"

	"monitor/internal/wire"
)

// SystemInfo describes the host. Missing details are left empty.
func (c *Collector) SystemInfo() wire.SystemInfo {
	info := wire.SystemInfo{Arch: runtime.GOARCH, IPs: hostIPs()}
	info.Hostname, _ = c.read("proc/sys/kernel/hostname")
	info.Kernel, _ = c.read("proc/sys/kernel/osrelease")

	release, _ := c.read("etc/os-release")
	for _, line := range strings.Split(release, "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			info.OS = strings.Trim(v, `"'`)
		}
	}
	stat, _ := c.read("proc/stat")
	for _, line := range strings.Split(stat, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "btime" {
			info.BootTime, _ = strconv.ParseInt(f[1], 10, 64)
		} else if len(f) > 0 && len(f[0]) > 3 && strings.HasPrefix(f[0], "cpu") {
			info.Cores++
		}
	}
	cpuinfo, _ := c.read("proc/cpuinfo")
	hypervisor := false
	for _, line := range strings.Split(cpuinfo, "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch strings.TrimSpace(k) {
		case "model name":
			info.CPUModel = strings.TrimSpace(v)
		case "flags":
			hypervisor = hypervisor || strings.Contains(v, " hypervisor")
		}
	}
	var mem wire.Memory
	if c.collectMemory(&mem) == nil {
		info.MemoryTotal = mem.Total
	}
	info.Virtualization = c.virtualization(hypervisor)
	return info
}

func (c *Collector) virtualization(hypervisor bool) string {
	for file, name := range map[string]string{".dockerenv": "docker", "run/.containerenv": "podman"} {
		if _, err := os.Stat(c.path(file)); err == nil {
			return name
		}
	}
	vendor, _ := c.read("sys/class/dmi/id/sys_vendor")
	product, _ := c.read("sys/class/dmi/id/product_name")
	dmi := strings.ToLower(vendor + " " + product)
	for _, v := range []string{"kvm", "qemu", "vmware", "virtualbox", "xen", "amazon ec2", "google", "microsoft corporation virtual", "digitalocean", "openstack"} {
		if strings.Contains(dmi, v) {
			return v
		}
	}
	if hypervisor {
		return "virtual machine"
	}
	return ""
}

func hostIPs() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.IsGlobalUnicast() {
			out = append(out, ip.IP.String())
		}
	}
	return out
}
