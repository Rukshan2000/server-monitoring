package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"monitor/internal/wire"
)

// "Accepted publickey for root from 203.0.113.5 port 5022 ssh2: ED25519 SHA256:abc"
var acceptedLogin = regexp.MustCompile(`^Accepted (\S{1,64}) for (\S{1,64}) from ([0-9A-Fa-f:.%a-z]{1,64}) port \d+ ssh2(?:: \S+ (SHA256:\S{1,64}))?`)

// Logins returns accepted SSH logins after the given time, oldest first. It needs the
// systemd-journal group; without it journalctl shows nothing.
func Logins(ctx context.Context, after time.Time) []wire.Login {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "-t", "sshd", "-t", "sshd-session",
		"--since=@"+strconv.FormatInt(after.Unix(), 10), "--output=json", "--quiet").Output()
	if err != nil {
		return nil
	}
	return parseLogins(bytes.NewReader(out), after)
}

func parseLogins(r io.Reader, after time.Time) []wire.Login {
	var found []wire.Login
	for lines := bufio.NewScanner(r); lines.Scan() && len(found) < wire.MaxLogins; {
		var entry struct {
			Message string `json:"MESSAGE"`
			Micros  string `json:"__REALTIME_TIMESTAMP"`
		}
		// Messages that are not text decode as an error and cannot be a login line.
		if json.Unmarshal(lines.Bytes(), &entry) != nil {
			continue
		}
		m := acceptedLogin.FindStringSubmatch(entry.Message)
		micros, err := strconv.ParseInt(entry.Micros, 10, 64)
		if at := time.UnixMicro(micros).UTC(); m != nil && err == nil && at.After(after) {
			found = append(found, wire.Login{At: at, Method: m[1], User: m[2], IP: m[3], Key: m[4]})
		}
	}
	return found
}
