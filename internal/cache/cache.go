// Package cache writes the files azplint keeps between runs.
package cache

import (
	"os"
	"path/filepath"
	"time"
)

// Write writes a file, and the directories above it, through a new file
// beside it, so a run that reads it never sees half. The directories are
// this user's only: the cache may hold the organization's variables. It is a
// cache: failing to write it costs a later run its fallback only, so the error
// is for tests.
func Write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name()) // the error that matters is err
	}
	return err
}

// When says when something was fetched, as the warnings of a fallback do.
func When(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
