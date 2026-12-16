package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"monitor/internal/wire"
)

// Health reads security and database state without root and without any credentials.
func (c *Collector) Health(ctx context.Context) *wire.Health {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	h := &wire.Health{PublicPorts: []int{}, Databases: []wire.Database{}}
	h.Firewall, h.FirewallActive = c.firewall(ctx)
	h.SSHRootLogin, h.SSHPasswordAuth = c.sshd()
	h.FailedLogins = failedLogins(ctx)
	h.Updates, h.SecurityUpdates = c.updates()
	_, err := os.Stat(c.path("run/reboot-required"))
	h.RebootRequired = err == nil
	c.listeners(ctx, h)
	return h
}

func (c *Collector) firewall(ctx context.Context) (string, bool) {
	// ufw's unit stays "active" when the firewall is disabled, so read its setting.
	conf, err := c.read("etc/ufw/ufw.conf")
	ufw := err == nil
	if ufw && strings.Contains(strings.ToLower(conf), "\nenabled=yes") {
		return "ufw", true
	}
	for _, unit := range []string{"firewalld", "nftables"} {
		if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil {
			return unit, true
		}
	}
	if ufw {
		return "ufw", false
	}
	return "", false
}

// sshd returns PermitRootLogin and PasswordAuthentication. As in sshd, the first value wins,
// with the drop-in files (included at the top of the standard configuration) read first.
// An unreadable drop-in might override anything after it, so later values stay unknown.
func (c *Collector) sshd() (root, password string) {
	if _, err := c.read("etc/ssh/sshd_config"); err != nil {
		return "", ""
	}
	files, _ := filepath.Glob(c.path("etc/ssh/sshd_config.d/*.conf"))
	slices.Sort(files)
	found := map[string]string{}
	for _, file := range append(files, c.path("etc/ssh/sshd_config")) {
		b, err := os.ReadFile(file)
		if err != nil {
			return found["permitrootlogin"], found["passwordauthentication"]
		}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(strings.ToLower(line))
			if len(f) > 0 && f[0] == "match" {
				break
			}
			if len(f) >= 2 && found[f[0]] == "" {
				found[f[0]] = f[1][:min(len(f[1]), 32)]
			}
		}
	}
	// OpenSSH defaults.
	if found["permitrootlogin"] == "" {
		found["permitrootlogin"] = "prohibit-password"
	}
	if found["passwordauthentication"] == "" {
		found["passwordauthentication"] = "yes"
	}
	return found["permitrootlogin"], found["passwordauthentication"]
}

var failedLogin = regexp.MustCompile(`^(Failed \S+ for |Invalid user )`)

// failedLogins counts rejected SSH logins of the last day; nil when the journal is not readable.
func failedLogins(ctx context.Context) *int {
	// Without the group, journalctl shows nothing and still succeeds, which would read as zero.
	group, err := user.LookupGroup("systemd-journal")
	if err != nil {
		return nil
	}
	gid, _ := strconv.Atoi(group.Gid)
	groups, _ := os.Getgroups()
	if os.Geteuid() != 0 && !slices.Contains(groups, gid) {
		return nil
	}
	cmd := exec.CommandContext(ctx, "journalctl", "-t", "sshd", "-t", "sshd-session", "--since=-24h", "--output=cat", "--quiet")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	n := 0
	for lines := bufio.NewScanner(out); lines.Scan(); {
		if failedLogin.Match(lines.Bytes()) {
			n++
		}
	}
	if cmd.Wait() != nil {
		return nil
	}
	return &n
}

var (
	allUpdates      = regexp.MustCompile(`(?m)^(\d+) (?:updates? can be|packages? can be)`)
	securityUpdates = regexp.MustCompile(`(?m)^(\d+) (?:of these updates (?:is a|are) (?:standard )?security|updates? (?:is a|are) (?:standard )?security)`)
)

// updates reads the summary Ubuntu maintains. Other distributions report unknown.
func (c *Collector) updates() (all, security *int) {
	text, err := c.read("var/lib/update-notifier/updates-available")
	if err != nil {
		return nil, nil
	}
	count := func(re *regexp.Regexp) *int {
		n := 0
		if m := re.FindStringSubmatch(text); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		return &n
	}
	return count(allUpdates), count(securityUpdates)
}

var databasePorts = map[int]string{3306: "MySQL/MariaDB", 5432: "PostgreSQL", 6379: "Redis", 9200: "Elasticsearch", 11211: "Memcached", 27017: "MongoDB"}

// listeners fills in the ports open beyond loopback and the databases found.
func (c *Collector) listeners(ctx context.Context, h *wire.Health) {
	public := map[int]bool{}
	address := map[int]net.IP{} // where to reach each listening database
	for _, file := range []string{"proc/net/tcp", "proc/net/tcp6"} {
		text, _ := c.read(file)
		for _, line := range strings.Split(text, "\n") {
			f := strings.Fields(line)
			if len(f) < 4 || f[3] != "0A" { // LISTEN
				continue
			}
			ip, port, ok := parseAddr(f[1])
			if !ok {
				continue
			}
			if !ip.IsLoopback() {
				public[port] = true
			}
			if databasePorts[port] != "" && (address[port] == nil || ip.IsLoopback()) {
				address[port] = ip
			}
		}
	}
	for port := range public {
		h.PublicPorts = append(h.PublicPorts, port)
	}
	slices.Sort(h.PublicPorts)
	h.PublicPorts = h.PublicPorts[:min(len(h.PublicPorts), wire.MaxPorts)]
	for port, ip := range address {
		if ip.IsUnspecified() {
			ip = net.IPv4(127, 0, 0, 1)
		}
		db := wire.Database{Engine: databasePorts[port], Port: port, Public: public[port]}
		start := time.Now()
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if err == nil {
			db.Up, db.LatencyMS = true, float64(time.Since(start).Microseconds())/1000
			conn.Close()
		}
		h.Databases = append(h.Databases, db)
	}
	slices.SortFunc(h.Databases, func(a, b wire.Database) int { return a.Port - b.Port })
}

// parseAddr decodes "0100007F:1538": the address is stored as native-endian 32-bit words.
func parseAddr(s string) (net.IP, int, bool) {
	host, port, _ := strings.Cut(s, ":")
	raw, err := hex.DecodeString(host)
	n, err2 := strconv.ParseUint(port, 16, 16)
	if err != nil || err2 != nil || (len(raw) != 4 && len(raw) != 16) {
		return nil, 0, false
	}
	for i := 0; i < len(raw); i += 4 {
		binary.BigEndian.PutUint32(raw[i:], binary.LittleEndian.Uint32(raw[i:]))
	}
	return net.IP(raw), int(n), true
}
