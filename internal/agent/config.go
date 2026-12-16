package agent

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"monitor/internal/wire"
)

// Version is set at build time with -ldflags "-X monitor/internal/agent.Version=1.2.3".
var Version = "dev"

// Duration reads and writes as "10s" in the config file.
type Duration time.Duration

func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	*d = Duration(v)
	return err
}

type Config struct {
	ServerURL    string   `json:"server_url"`
	Token        string   `json:"token"`
	AgentUID     string   `json:"agent_uid"`
	Interval     Duration `json:"interval"`
	Timeout      Duration `json:"timeout"`
	QueueDir     string   `json:"queue_dir"`
	QueueMax     int      `json:"queue_max"`               // samples kept while the server is unreachable
	CAFile       string   `json:"ca_file,omitempty"`       // extra trusted certificate authority
	InsecureHTTP bool     `json:"insecure_http,omitempty"` // allow plain HTTP to a non-loopback server
}

// DefaultConfig keeps 24 hours of samples at the default interval.
func DefaultConfig() Config {
	return Config{Interval: Duration(10 * time.Second), Timeout: Duration(15 * time.Second),
		QueueDir: "/var/lib/monitor-agent/queue", QueueMax: 8640}
}

func (c *Config) validate() error {
	u, err := url.Parse(c.ServerURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("server URL must look like https://monitor.example.com")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme == "http" && !loopback && !c.InsecureHTTP {
		return errors.New("refusing to send the agent token over plain HTTP; use https")
	}
	if i := time.Duration(c.Interval); i < 5*time.Second || i > time.Hour {
		return errors.New("interval must be 5s to 1h")
	}
	if time.Duration(c.Timeout) <= 0 || c.QueueMax < 1 || c.QueueDir == "" {
		return errors.New("timeout, queue_max and queue_dir must be set")
	}
	return nil
}

func LoadConfig(path string) (Config, error) {
	c := DefaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.validate()
}

// Save writes the config readable by its owner only, since it holds the token.
func (c Config) Save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFile(path, b)
}

// writeFile replaces a file atomically with mode 0600.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after the rename
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (c Config) httpClient() (*http.Client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("ca_file holds no certificate")
		}
		t.TLSClientConfig.RootCAs = pool
	}
	return &http.Client{Transport: t, Timeout: time.Duration(c.Timeout),
		// A redirect could carry the token elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// Enroll exchanges a single-use enrollment token for the agent token and returns the completed config.
func Enroll(ctx context.Context, c Config, enrollmentToken string, info wire.SystemInfo) (Config, error) {
	if err := c.validate(); err != nil {
		return c, err
	}
	client, err := c.httpClient()
	if err != nil {
		return c, err
	}
	uid := make([]byte, 16)
	rand.Read(uid)
	c.AgentUID = hex.EncodeToString(uid)
	var out wire.EnrollResponse
	err = post(ctx, client, c.ServerURL+"/api/agent/enroll", "", false,
		wire.EnrollRequest{Token: enrollmentToken, AgentUID: c.AgentUID, Version: Version, System: info}, &out)
	c.Token = out.Token
	return c, err
}
