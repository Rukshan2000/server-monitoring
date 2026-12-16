package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"monitor/internal/wire"
)

// Queue is a bounded on-disk FIFO of samples, one file each, so they survive restarts and outages.
type Queue struct {
	dir string
	max int
}

func OpenQueue(dir string, max int) (*Queue, error) {
	return &Queue{dir, max}, os.MkdirAll(dir, 0o700)
}

// names returns queued files, oldest first (ReadDir sorts, and names are fixed-width timestamps).
func (q *Queue) names() ([]string, error) {
	entries, err := os.ReadDir(q.dir)
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	return out, err
}

// Push stores a sample, discarding the oldest ones when the queue is full.
func (q *Queue) Push(s *wire.Sample) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	name := strconv.FormatInt(s.TS.UnixNano(), 10)
	name = strings.Repeat("0", max(0, 20-len(name))) + name + ".json"
	if err := writeFile(filepath.Join(q.dir, name), b); err != nil {
		return err
	}
	names, err := q.names()
	if err != nil {
		return err
	}
	if extra := len(names) - q.max; extra > 0 {
		slog.Warn("queue full, discarding oldest samples", "count", extra)
		q.Remove(names[:extra])
	}
	return nil
}

// Peek returns up to n of the oldest samples without removing them. Unreadable files are discarded.
func (q *Queue) Peek(n int) (names []string, samples []wire.Sample, err error) {
	all, err := q.names()
	if err != nil {
		return nil, nil, err
	}
	for _, name := range all {
		if len(samples) == n {
			break
		}
		b, err := os.ReadFile(filepath.Join(q.dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // trimmed meanwhile
		} else if err != nil {
			return nil, nil, err
		}
		var s wire.Sample
		if err := json.Unmarshal(b, &s); err != nil {
			slog.Warn("discarding corrupt queue file", "file", name, "err", err)
			q.Remove([]string{name})
			continue
		}
		names, samples = append(names, name), append(samples, s)
	}
	return names, samples, nil
}

func (q *Queue) Remove(names []string) {
	for _, name := range names {
		if err := os.Remove(filepath.Join(q.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Error("cannot remove queue file", "err", err)
		}
	}
}
