package main

import (
	"io"
	"strings"
	"sync"
)

var recentLogs = NewRecentLogBuffer(100)

type RecentLogBuffer struct {
	mu      sync.RWMutex
	max     int
	entries []string
}

type logOutput struct {
	outputs []io.Writer
}

func NewRecentLogBuffer(max int) *RecentLogBuffer {
	return &RecentLogBuffer{max: max}
}

func newLogOutput(outputs ...io.Writer) io.Writer {
	return &logOutput{outputs: outputs}
}

func (w *logOutput) Write(p []byte) (int, error) {
	for _, out := range w.outputs {
		if out == nil {
			continue
		}
		if _, err := out.Write(p); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (b *RecentLogBuffer) Write(p []byte) (int, error) {
	text := strings.TrimRight(string(p), "\n")
	if text == "" {
		return len(p), nil
	}

	lines := strings.Split(text, "\n")
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		b.entries = append(b.entries, line)
		if len(b.entries) > b.max {
			b.entries = b.entries[len(b.entries)-b.max:]
		}
	}

	return len(p), nil
}

func (b *RecentLogBuffer) List() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	out := make([]string, len(b.entries))
	copy(out, b.entries)
	return out
}
