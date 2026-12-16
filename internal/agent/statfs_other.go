//go:build !linux

package agent

import "errors"

// The agent only runs on Linux; this lets its parsers be tested elsewhere.
func statfs(string) (fsStat, error) { return fsStat{}, errors.ErrUnsupported }
