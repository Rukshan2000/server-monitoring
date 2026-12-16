package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const maxBinary = 64 << 20

// VerifyRelease checks an ed25519 signature against a PEM public key.
func VerifyRelease(publicPEM, data, sig []byte) error {
	block, _ := pem.Decode(publicPEM)
	if block == nil {
		return errors.New("invalid public key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return err
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok || !ed25519.Verify(pub, data, sig) {
		return errors.New("signature verification failed")
	}
	return nil
}

// newer reports whether version a is above b, comparing dotted numbers. Unparsable versions never are.
func newer(a, b string) bool {
	parse := func(v string) (out []int) {
		for _, p := range strings.Split(strings.TrimPrefix(v, "v"), ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	x, y := parse(a), parse(b)
	if x == nil {
		return false
	}
	for i := 0; i < len(x); i++ {
		if i >= len(y) || x[i] != y[i] {
			return i >= len(y) || x[i] > y[i]
		}
	}
	return false
}

func download(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned %d", url, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBinary+1))
	if len(b) > maxBinary {
		return nil, errors.New("download too large")
	}
	return b, err
}

// Update replaces the binary at target with a newer signed release, reporting whether it did.
// Downgrades are refused, so a compromised server cannot bring back an old vulnerable build.
func Update(ctx context.Context, c Config, publicPEM []byte, target string) (bool, error) {
	client, err := c.httpClient()
	if err != nil {
		return false, err
	}
	client.Timeout = 0 // ctx bounds the download
	url := c.ServerURL + "/download/agent-linux-" + runtime.GOARCH
	binary, err := download(ctx, client, url)
	if err != nil {
		return false, err
	}
	sig, err := download(ctx, client, url+".sig")
	if err != nil {
		return false, err
	}
	if err := VerifyRelease(publicPEM, binary, sig); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".agent-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(binary)
	if err = errors.Join(err, f.Chmod(0o755), f.Close()); err != nil {
		return false, err
	}
	out, err := exec.CommandContext(ctx, f.Name(), "version").Output()
	if err != nil {
		return false, fmt.Errorf("new binary does not run: %w", err)
	}
	if !newer(strings.TrimSpace(string(out)), Version) {
		return false, nil
	}
	return true, os.Rename(f.Name(), target)
}
