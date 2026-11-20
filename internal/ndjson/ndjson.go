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
	bw        *bufio.Writer
	flushEach bool
}

// New returns a buffered sink over w that flushes on snapshots. Call Close to flush.
func New(w io.Writer) *Sink { return &Sink{bw: bufio.NewWriterSize(w, 64<<10)} }

// NewLive returns a sink over w that flushes after every event, for wall-clock runs where each
// tick must be readable as it happens.
func NewLive(w io.Writer) *Sink {
	s := New(w)
	s.flushEach = true
	return s
}

// Publish writes body and a newline. Snapshots always flush, so buffered output is readable
// within one snapshot interval; a live sink flushes every event.
func (s *Sink) Publish(kind string, body []byte) error {
	if _, err := s.bw.Write(body); err != nil {
		return fmt.Errorf("ndjson: write: %w", err)
	}
	if err := s.bw.WriteByte('\n'); err != nil {
		return fmt.Errorf("ndjson: write: %w", err)
	}
	if s.flushEach || kind == engine.KindSnapshot {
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
