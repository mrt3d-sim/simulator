// Package ndjson is an engine sink that writes one JSON event per line.
package ndjson

import (
	"bufio"
	"fmt"
	"io"

	"github.com/mrt3d-sim/simulator/internal/engine"
)

// Sink writes events as NDJSON. It is not safe for concurrent use; the engine publishes from one
// goroutine.
type Sink struct {
	bw *bufio.Writer
}

// New returns a buffered sink over w. Call Close to flush.
func New(w io.Writer) *Sink { return &Sink{bw: bufio.NewWriterSize(w, 64<<10)} }

// Publish writes body and a newline. Snapshots flush, so live output is readable within one
// snapshot interval.
func (s *Sink) Publish(kind string, body []byte) error {
	if _, err := s.bw.Write(body); err != nil {
		return fmt.Errorf("ndjson: write: %w", err)
	}
	if err := s.bw.WriteByte('\n'); err != nil {
		return fmt.Errorf("ndjson: write: %w", err)
	}
	if kind == engine.KindSnapshot {
		return s.Flush()
	}
	return nil
}

// Flush writes buffered events to the underlying writer.
func (s *Sink) Flush() error {
	if err := s.bw.Flush(); err != nil {
		return fmt.Errorf("ndjson: flush: %w", err)
	}
	return nil
}

// Close flushes buffered events.
func (s *Sink) Close() error { return s.Flush() }
