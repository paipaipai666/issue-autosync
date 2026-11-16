package logging

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

type Logger struct {
	file   *os.File
	logger *log.Logger
}

func New(dir string, issueNumber int) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	name := fmt.Sprintf("issue-%d-%s.log", issueNumber, time.Now().UTC().Format("2006-01-02T15-04-05"))
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	return &Logger{
		file:   file,
		logger: log.New(io.MultiWriter(file, os.Stdout), "", log.LstdFlags|log.LUTC),
	}, nil
}

func (logger *Logger) Printf(format string, args ...any) {
	logger.logger.Printf(format, args...)
}

func (logger *Logger) Close() error {
	return logger.file.Close()
}
