package ndjson

import (
	"bytes"
	"errors"
	"testing"
)

func TestSinkLinesAndFlush(t *testing.T) {
	var buf bytes.Buffer
	s := New(&buf)
	if err := s.Publish("delta", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("delta flushed early: %q", buf.String())
	}
	if err := s.Publish("snapshot", []byte(`{"b":2}`)); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "{\"a\":1}\n{\"b\":2}\n"; got != want {
		t.Fatalf("after snapshot %q, want %q", got, want)
	}
	if err := s.Publish("delta", []byte(`{"c":3}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n"; got != want {
		t.Fatalf("after Close %q, want %q", got, want)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

func TestSinkWriteError(t *testing.T) {
	s := New(failWriter{})
	_ = s.Publish("snapshot", []byte(`{}`))
	if err := s.Close(); err == nil {
		t.Fatal("Close returned nil after write failure")
	}
}

func TestSinkLiveFlushesEachEvent(t *testing.T) {
	var buf bytes.Buffer
	s := NewLive(&buf)
	if err := s.Publish("delta", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "{\"a\":1}\n"; got != want {
		t.Fatalf("live delta not flushed: %q, want %q", got, want)
	}
}
