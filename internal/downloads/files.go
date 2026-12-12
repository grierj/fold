// Package downloads handles retention of sealed exports and audit releases.
package downloads

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func ReadyAt(name string) (time.Time, bool) {
	base, sealed := strings.CutSuffix(name, ".sealed")
	i := strings.LastIndexByte(base, '-')
	n, err := strconv.ParseInt(base[i+1:], 10, 64)
	return time.Unix(n, 0), sealed && i > 0 && err == nil
}

func Remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// A failed removal must not prevent the remaining expired files being deleted.
func RemoveMatching(dir string, match func(string) bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if match(entry.Name()) {
			err = errors.Join(err, Remove(filepath.Join(dir, entry.Name())))
		}
	}
	return err
}

func Sweep(dir string, now time.Time, keep time.Duration) error {
	return RemoveMatching(dir, func(name string) bool {
		t, ok := ReadyAt(name)
		return !ok || !now.Before(t.Add(keep))
	})
}
