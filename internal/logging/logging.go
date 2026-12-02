package logging

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type syncFileWriter struct {
	mu   sync.Mutex
	file *os.File
}

func (s *syncFileWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file.Write(p)
}

type Logger struct {
	file   *os.File
	writer *syncFileWriter
	logger *log.Logger
}

func New(dir string, issueNumber int) (*Logger, error) {
	return NewForRepo(dir, "", issueNumber)
}

func NewForRepo(dir, repo string, issueNumber int) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	stamp := time.Now().UTC().Format("2006-01-02T15-04-05")
	name := fmt.Sprintf("issue-%d-%s.log", issueNumber, stamp)
	if strings.TrimSpace(repo) != "" {
		slug := strings.ReplaceAll(strings.TrimSpace(repo), "/", "-")
		name = fmt.Sprintf("issue-%s-%d-%s.log", slug, issueNumber, stamp)
	}
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	sfw := &syncFileWriter{file: file}
	return &Logger{
		file:   file,
		writer: sfw,
		logger: log.New(io.MultiWriter(sfw, os.Stdout), "", log.LstdFlags|log.LUTC),
	}, nil
}

func (logger *Logger) Printf(format string, args ...any) {
	logger.logger.Printf(format, args...)
}

// Writer returns a concurrency-safe writer backed by the log file for streaming subprocess output.
func (logger *Logger) Writer() io.Writer {
	if logger == nil || logger.writer == nil {
		return nil
	}
	return logger.writer
}

// Path returns the log file path, so a run record can point at its own log.
func (logger *Logger) Path() string {
	if logger == nil || logger.file == nil {
		return ""
	}
	return logger.file.Name()
}

func (logger *Logger) Close() error {
	return logger.file.Close()
}

func CleanupOldLogs(dir string, retentionDays int, now time.Time) (int, error) {
	if retentionDays <= 0 || strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read log directory: %w", err)
	}

	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "issue-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if rmErr := os.Remove(filepath.Join(dir, name)); rmErr == nil {
				removed++
			}
		}
	}
	return removed, nil
}
