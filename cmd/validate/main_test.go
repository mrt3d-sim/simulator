package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/testenv"
)

const snap = `{"type":"snapshot","seq":0,"station_id":"BHI","sim_time":"07:00:00","emitted_at":"2026-11-20T02:00:00Z","clock":{"day_type":"weekday","multiplier":1,"paused":false,"seed":42},"trains":[],"platforms":[{"track":1,"waiting":0,"occupancy":0,"crowd_level":"normal"},{"track":2,"waiting":0,"occupancy":0,"crowd_level":"normal"}],"facilities":[],"alerts":[],"incidents":[],"recent_departures":[]}`
const delta = `{"type":"delta","seq":%d,"station_id":"BHI","sim_time":"07:00:01","emitted_at":"2026-11-20T02:00:00Z"}`

func runFile(t *testing.T, content string) (int, string) {
	t.Helper()
	dir := testenv.ContractsDir(t)
	p := filepath.Join(t.TempDir(), "e.ndjson")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--contracts", dir, p}, &out, &errb)
	return code, strings.ReplaceAll(out.String(), p, "FILE")
}

func TestValidateCLI(t *testing.T) {
	d1 := strings.Replace(delta, "%d", "1", 1)
	d0 := strings.Replace(delta, "%d", "0", 1)
	code, out := runFile(t, snap+"\n"+d1+"\n")
	if code != 0 || out != "FILE: 2 events (1 snapshots, 1 deltas), 0 violations\n" {
		t.Fatalf("good file: code=%d out=%q", code, out)
	}
	code, out = runFile(t, d1+"\n")
	if code != 1 || !strings.Contains(out, "FILE:1: first event must be a snapshot") {
		t.Fatalf("delta first: code=%d out=%q", code, out)
	}
	code, out = runFile(t, snap+"\n"+d1+"\n"+d0+"\n")
	if code != 1 || !strings.Contains(out, "FILE:3: seq 0 decreased from 1") || !strings.HasSuffix(out, "1 violations\n") {
		t.Fatalf("seq decrease: code=%d out=%q", code, out)
	}
	code, out = runFile(t, snap+"\nnot json\n")
	if code != 1 || !strings.Contains(out, "FILE:2: invalid JSON") {
		t.Fatalf("bad json: code=%d out=%q", code, out)
	}
}

func TestValidateUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb); code != 2 {
		t.Fatalf("code=%d", code)
	}
	errb.Reset()
	if code := run([]string{"--help"}, &out, &errb); code != 0 || !strings.Contains(errb.String(), "usage: validate") {
		t.Fatalf("--help: code=%d stderr=%q", code, errb.String())
	}
}
