package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked indicates the lock file is currently held by another process.
var ErrLocked = errors.New("lock already held")

// Guard holds an exclusive non-blocking OS file lock.
type Guard struct {
	file *os.File
}

// Acquire opens path (creating parent directories with 0700) and acquires a non-blocking exclusive lock.
func Acquire(path string) (*Guard, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Guard{file: file}, nil
}

// Release unlocks and closes the underlying lock file.
func (g *Guard) Release() error {
	if g == nil || g.file == nil {
		return nil
	}
	file := g.file
	g.file = nil
	unlockErr := unlockFile(file)
	closeErr := file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
