package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHealth(t *testing.T) {
	root := t.TempDir()
	write := func(path, text string) {
		p := filepath.Join(root, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("etc/ufw/ufw.conf", "# x\nENABLED=yes\n")
	write("etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\nPermitRootLogin yes\nPasswordAuthentication yes\nMatch User a\nX11Forwarding no\n")
	write("etc/ssh/sshd_config.d/50.conf", "PasswordAuthentication no\n")
	write("var/lib/update-notifier/updates-available", "\n12 updates can be applied immediately.\n3 of these updates are standard security updates.\n")
	// 127.0.0.1:5432 and 0.0.0.0:22 listening; an established connection is ignored.
	write("proc/net/tcp", "header\n0: 0100007F:1538 00000000:0000 0A\n1: 00000000:0016 00000000:0000 0A\n2: 00000000:0050 00000000:0000 01\n")
	write("proc/net/tcp6", "header\n0: 00000000000000000000000001000000:18EB 00000000000000000000000000000000:0000 0A\n")

	h := (&Collector{root: root}).Health(context.Background())
	if h.Firewall != "ufw" || !h.FirewallActive || h.SSHRootLogin != "yes" || h.SSHPasswordAuth != "no" {
		t.Fatalf("%+v", h)
	}
	if h.Updates == nil || *h.Updates != 12 || *h.SecurityUpdates != 3 {
		t.Fatal("updates", h.Updates, h.SecurityUpdates)
	}
	if len(h.PublicPorts) != 1 || h.PublicPorts[0] != 22 {
		t.Fatal("ports", h.PublicPorts)
	}
	if len(h.Databases) != 2 || h.Databases[0].Port != 5432 || h.Databases[0].Public || h.Databases[1].Port != 6379 {
		t.Fatal("databases", h.Databases)
	}
}
