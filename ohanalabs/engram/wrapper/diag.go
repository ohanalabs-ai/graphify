package wrapper

import (
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Diagnostics (owner 2026-12-04: "we need to get the stderr tail for the code-intelligence runs"). The Substrate runner
// keeps an analyzer's stderr only in memory and never logs it, so the wrapper keeps its own copy: every line the wrapper
// writes AND the tool's output go through Stderr, and the last DiagMax bytes become $ENGRAM_OUT/diagnostics.txt, a
// declared `produces` artifact (collected for exit 0 and 1).

// DiagMax is the tail kept in diagnostics.txt (the runner's own tail is 8 KiB too).
const DiagMax = 8 << 10

// Diag is the tail buffer; safe for the tool's stderr and the wrapper's lines writing at once.
type Diag struct {
	mu  sync.Mutex
	b   []byte
	max int
}

// NewDiag returns an empty tail of DiagMax bytes.
func NewDiag() *Diag { return &Diag{max: DiagMax} }

func (d *Diag) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.b = append(d.b, p...)
	if len(d.b) > d.max {
		d.b = d.b[len(d.b)-d.max:]
	}
	return len(p), nil
}

// Bytes is the current tail.
func (d *Diag) Bytes() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.b...)
}

// WriteFile writes the tail to $ENGRAM_OUT/diagnostics.txt.
func (d *Diag) WriteFile(e Env) error {
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(e.Out, "diagnostics.txt"), d.Bytes(), 0o644)
}

// Stderr is where the wrapper and every tool it starts write diagnostics: os.Stderr, and in main also a Diag.
var Stderr io.Writer = os.Stderr
