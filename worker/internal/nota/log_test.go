package nota

import (
	"io"
	"log/slog"
	"sync"
)

type penulisAman struct {
	mu sync.Mutex
	w  io.Writer
}

func (p *penulisAman) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w.Write(b)
}

func slogKe(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(&penulisAman{w: w}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
