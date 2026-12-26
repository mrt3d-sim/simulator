package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/engine"
	"github.com/mrt3d-sim/simulator/internal/schema"
	"github.com/mrt3d-sim/simulator/internal/testenv"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func runArgs(t *testing.T, e map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, env(e), &out, &errb)
	return code, out.String(), errb.String()
}

func TestSIM23_SeedLogged(t *testing.T) {
	base := []string{"--stdout", "--fast", "--start", "07:00:00", "--until", "07:00:10"}
	code, _, stderr := runArgs(t, map[string]string{"SIM_SEED": "7"}, base...)
	if code != 0 || !strings.Contains(stderr, `"seed":7`) || !strings.Contains(stderr, `"msg":"start"`) {
		t.Fatalf("env seed: code %d stderr %s", code, stderr)
	}
	code, _, stderr = runArgs(t, map[string]string{"SIM_SEED": "7"}, append([]string{"--seed", "9"}, base...)...)
	if code != 0 || !strings.Contains(stderr, `"seed":9`) || strings.Contains(stderr, `"seed":7`) {
		t.Fatalf("flag seed: code %d stderr %s", code, stderr)
	}
	for _, want := range []string{`"day_type":"weekday"`, `"start":"07:00:00"`, `"multiplier":1`, `"mode":"stdout"`} {
		if !strings.Contains(stderr, want) {
			t.Errorf("start line missing %s: %s", want, stderr)
		}
	}
}

func validateLines(t *testing.T, data string) (deltas, snaps int, first string) {
	t.Helper()
	v, err := schema.Load(testenv.ContractsDir(t))
	if err != nil {
		t.Fatalf("schema.Load: %v", err)
	}
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		line := sc.Bytes()
		if first == "" {
			first = string(line)
		}
		if err := v.Event(line); err != nil {
			t.Fatalf("event invalid: %v: %s", err, line)
		}
		switch {
		case bytes.Contains(line, []byte(`"type":"delta"`)):
			deltas++
		case bytes.Contains(line, []byte(`"type":"snapshot"`)):
			snaps++
		}
	}
	return deltas, snaps, first
}

func TestSIM24_StdoutNoBroker(t *testing.T) {
	code, stdout, stderr := runArgs(t, nil, "--stdout", "--fast", "--start", "07:00:00", "--until", "07:00:10")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	d, s, _ := validateLines(t, stdout)
	if d != 10 || s < 2 {
		t.Fatalf("deltas %d snapshots %d, want 10 and >= 2", d, s)
	}
}

func TestSIM25_RecordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.ndjson")
	code, stdout, stderr := runArgs(t, nil, "--record", path, "--fast", "--start", "07:00:00", "--until", "07:00:10")
	if code != 0 || stdout != "" {
		t.Fatalf("exit %d stdout %q: %s", code, stdout, stderr)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("record file mode %v (err %v), want 0644", st.Mode().Perm(), err)
	}
	d, _, first := validateLines(t, string(b))
	if d != 10 || !strings.Contains(first, `"type":"snapshot"`) {
		t.Fatalf("deltas %d first %.60s", d, first)
	}
}

// The time before the recording lies beside it, up to its first message, and not in it.
func TestSIM31_HistoryBesideRecording(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.ndjson")
	if code, _, stderr := runArgs(t, nil, "--record", path, "--fast", "--start", "07:20:00", "--until", "07:20:20"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	recording, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(strings.TrimSuffix(path, ".ndjson") + ".history.json")
	if err != nil {
		t.Fatal(err)
	}
	var first contracts.Snapshot
	line, _, _ := strings.Cut(string(recording), "\n")
	if err := errors.Join(json.Unmarshal([]byte(line), &first), json.Unmarshal(b, &first.History)); err != nil {
		t.Fatal(err)
	}
	withHistory, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	validateLines(t, string(withHistory))
	if bytes.Contains(recording, []byte(`"history"`)) || first.History.From != "05:30:00" || len(first.History.Stops) == 0 {
		t.Fatalf("history from %s with %d stops; in the recording: %v", first.History.From, len(first.History.Stops), bytes.Contains(recording, []byte(`"history"`)))
	}
	for k, p := range first.History.Platforms {
		if now := math.Round(float64(first.Platforms[k].Occupancy) * 100); float64(p.OccupancyPct[len(p.OccupancyPct)-1]) != now {
			t.Fatalf("track %d: history ends with %d %%, the recording begins with %v %%", p.Track, p.OccupancyPct[len(p.OccupancyPct)-1], now)
		}
	}
}

func TestBadFlags(t *testing.T) {
	script := filepath.Join(t.TempDir(), "s.json")
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"multiplier", nil, []string{"--stdout", "--multiplier", "61"}, "multiplier"},
		{"multiplier zero", nil, []string{"--stdout", "--multiplier", "0"}, "multiplier"},
		{"start", nil, []string{"--stdout", "--start", "04:00:00"}, "start"},
		{"day-type", nil, []string{"--stdout", "--day-type", "sunday"}, "day-type"},
		{"seed negative", nil, []string{"--stdout", "--seed", "-1"}, "seed"},
		{"env multiplier", map[string]string{"SIM_MULTIPLIER": "abc"}, []string{"--stdout"}, "multiplier"},
		{"until without fast", nil, []string{"--stdout", "--until", "08:00:00"}, "until"},
		{"script without fast", nil, []string{"--stdout", "--script", script}, "script"},
		{"fast without sink", nil, []string{"--fast"}, "fast"},
		{"stdout and record", nil, []string{"--stdout", "--record", "x"}, "record"},
		{"until bad", nil, []string{"--stdout", "--fast", "--until", "25:00:00"}, "until"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runArgs(t, tc.env, tc.args...)
			if code != 2 || !strings.Contains(stderr, tc.want) || stdout != "" {
				t.Fatalf("code %d stdout %q stderr %q, want exit 2 naming %q", code, stdout, stderr, tc.want)
			}
		})
	}
}

// TestServiceErrorsAreLogLines (decision 195): in service mode a startup error is one JSON log
// line on stdout.
func TestServiceErrorsAreLogLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"bad env", map[string]string{"SIM_SEED": "abc"}, nil, "--seed (SIM_SEED)"},
		{"unknown flag", nil, []string{"--nope"}, "nope"},
		{"no broker URL", nil, nil, "AMQP_URL is not set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, _ := runArgs(t, tc.env, tc.args...)
			var line map[string]any
			if err := json.Unmarshal([]byte(stdout), &line); err != nil {
				t.Fatalf("stdout %q is not one JSON line: %v", stdout, err)
			}
			if code != 2 || line["ts"] == nil || line["level"] != "ERROR" || line["service"] != "simulator" ||
				!strings.Contains(stdout, tc.want) {
				t.Fatalf("code %d line %s, want exit 2 naming %q", code, stdout, tc.want)
			}
		})
	}
}

func TestAMQPURLInvalid(t *testing.T) {
	head, tail := "Zq9"+"Kp", "Xw7"+"Lm"
	for _, sep := range []string{"#", "/", "?", `"`} {
		url := "amqp://" + "u:" + head + sep + tail + "@127.0.0.1:1/"
		code, stdout, stderr := runArgs(t, map[string]string{"AMQP_URL": url, "HEALTH_ADDR": "127.0.0.1:0"})
		if code != 2 || !strings.Contains(stdout, "invalid AMQP_URL") {
			t.Fatalf("sep %q: code %d stdout %s", sep, code, stdout)
		}
		if out := stdout + stderr; strings.Contains(out, head) || strings.Contains(out, tail) {
			t.Fatalf("sep %q: output leaks part of the credential: %s", sep, out)
		}
	}
}

func TestConsumerFailureCancelsRun(t *testing.T) {
	started := make(chan struct{})
	close(started)
	for _, tc := range []struct {
		name       string
		err        error
		wantCancel bool
	}{
		{"failure", errors.New("boom"), true},
		{"engine stopped", engine.ErrNotRunning, false},
		{"clean", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var logb bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&logb, nil))
			err := runConsumer(ctx, cancel, log, started, func(context.Context) error { return tc.err })
			cancelled := ctx.Err() != nil
			if cancelled != tc.wantCancel || (err != nil) != tc.wantCancel {
				t.Fatalf("cancelled %v err %v, want cancel %v", cancelled, err, tc.wantCancel)
			}
			if tc.wantCancel && !strings.Contains(logb.String(), "command consumer failed") {
				t.Fatalf("no failure log: %s", logb.String())
			}
		})
	}
}

func TestStartLogHasNoURL(t *testing.T) {
	pass := "sec" + "ret"
	url := "amqp://" + "u:" + pass + "@127.0.0.1:1/"
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var out, errb bytes.Buffer
	code := run(ctx, nil, env(map[string]string{"AMQP_URL": url, "HEALTH_ADDR": "127.0.0.1:0"}), &out, &errb)
	stdout, stderr := out.String(), errb.String()
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d stderr %q: %s", code, stderr, stdout)
	}
	if strings.Contains(stdout, pass) {
		t.Fatalf("log leaks the credential: %s", stdout)
	}
	for _, want := range []string{"reconnecting", `"mode":"amqp"`, `"exchange":"mrt3d.events"`, `"queue":"mrt3d.commands"`} {
		if !strings.Contains(stdout, want) {
			t.Errorf("log lacks %s: %s", want, stdout)
		}
	}
}

func TestStdoutStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errb bytes.Buffer
	code := run(ctx, []string{"--stdout"}, env(nil), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), `"type":"snapshot"`) {
		t.Fatalf("no initial snapshot flushed: %q", out.String())
	}
}

type failFile struct {
	*os.File
	syncErr, closeErr error
}

func (f failFile) Sync() error { _ = f.File.Sync(); return f.syncErr }
func (f failFile) Close() error {
	_ = f.File.Close()
	return f.closeErr
}

func TestRecordFinishFailureExitsNonZero(t *testing.T) {
	for name, ff := range map[string]failFile{
		"close": {closeErr: errors.New("disk full")},
		"sync":  {syncErr: errors.New("io error")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "x.ndjson")
			if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			orig := createTemp
			createTemp = func(d string) (tempFile, error) {
				f, err := os.CreateTemp(d, ".record-*.tmp")
				ff.File = f
				return ff, err
			}
			t.Cleanup(func() { createTemp = orig })
			code, _, stderr := runArgs(t, nil, "--record", path, "--fast", "--start", "07:00:00", "--until", "07:00:03")
			if code == 0 || !strings.Contains(stderr, "--record") {
				t.Fatalf("code %d stderr %s, want non-zero naming --record", code, stderr)
			}
			if b, _ := os.ReadFile(path); string(b) != "old\n" {
				t.Fatalf("existing fixture replaced: %q", b)
			}
			if ents, _ := os.ReadDir(dir); len(ents) != 1 {
				t.Fatalf("temp file left behind: %v", ents)
			}
		})
	}
}

func TestStartupFailureKeepsExistingRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.ndjson")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, _ := runArgs(t, nil, "--record", path, "--fast", "--multiplier", "99")
	if code != 2 {
		t.Fatalf("code %d, want 2", code)
	}
	code, _, _ = runArgs(t, nil, "--record", path, "--fast", "--start", "23:59:59", "--until", "23:59:59")
	if code == 0 {
		t.Fatal("until == start succeeded")
	}
	if b, _ := os.ReadFile(path); string(b) != "old\n" {
		t.Fatalf("existing fixture touched: %q", b)
	}
}

func TestEnvErrorNamesVariable(t *testing.T) {
	tests := []struct{ env, val, flag string }{
		{"SIM_SEED", "abc", "--seed"},
		{"SIM_MULTIPLIER", "99", "--multiplier"},
		{"SIM_START_TIME", "04:00:00", "--start"},
		{"SIM_DAY_TYPE", "sunday", "--day-type"},
	}
	for _, tc := range tests {
		t.Run(tc.env, func(t *testing.T) {
			code, _, stderr := runArgs(t, map[string]string{tc.env: tc.val}, "--stdout")
			if want := "invalid " + tc.flag + " (" + tc.env + ")"; code != 2 || !strings.Contains(stderr, want) {
				t.Fatalf("code %d stderr %q, want %q", code, stderr, want)
			}
		})
	}
	_, _, stderr := runArgs(t, map[string]string{"SIM_SEED": "1"}, "--stdout", "--seed", "x")
	if strings.Contains(stderr, "SIM_SEED") {
		t.Fatalf("flag-sourced error names env: %s", stderr)
	}
}

func TestRecordMissingDirNamesTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodir", "x.ndjson")
	code, _, stderr := runArgs(t, nil, "--record", path, "--fast")
	if code != 1 || !strings.Contains(stderr, path) {
		t.Fatalf("code %d stderr %q, want exit 1 naming %s", code, stderr, path)
	}
}

func TestPLAT06_FixtureScript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.ndjson")
	code, _, stderr := runArgs(t, nil, "--record", path, "--seed", "42", "--day-type", "weekday",
		"--start", "06:55:00", "--until", "07:50:00", "--multiplier", "1", "--fast",
		"--script", "../../testdata/plat06-script.json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	validateLines(t, string(b))
	if got := clockModes(string(b)); len(got) != 1 || !got["recording"] {
		t.Fatalf("clock modes %v, want only recording, also after script commands", got)
	}

	type event struct {
		Type    string `json:"type"`
		Seq     int    `json:"seq"`
		SimTime string `json:"sim_time"`
		Alerts  []struct {
			ID        string            `json:"id"`
			Key       string            `json:"key"`
			ClearedAt string            `json:"cleared_at"`
			Params    map[string]string `json:"params"`
		} `json:"alerts"`
		Platforms []struct {
			Track      int    `json:"track"`
			CrowdLevel string `json:"crowd_level"`
		} `json:"platforms"`
		Incidents []struct {
			ClearedAt string `json:"cleared_at"`
		} `json:"incidents"`
		Facilities []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"facilities"`
	}
	var evs []event
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, e)
	}
	if first := evs[0]; first.Type != "snapshot" || first.Seq != 0 {
		t.Fatalf("first line %s seq %d, want snapshot seq 0", first.Type, first.Seq)
	}
	if last := evs[len(evs)-1]; last.SimTime != "07:50:00" {
		t.Fatalf("last sim_time %s, want 07:50:00", last.SimTime)
	}
	facility := func(e event, status string) bool {
		for _, f := range e.Facilities {
			if f.ID == "ESC-P2" && f.Status == status {
				return true
			}
		}
		return false
	}
	incidentCleared := func(in []struct {
		ClearedAt string `json:"cleared_at"`
	}) bool {
		for _, i := range in {
			if i.ClearedAt == "07:12:00" {
				return true
			}
		}
		return false
	}
	crowdedTrack := func(e event, track string) bool {
		for _, p := range e.Platforms {
			if strconv.Itoa(p.Track) == track && p.CrowdLevel == "crowded" {
				return true
			}
		}
		return false
	}
	var out, cleared bool
	crowdRaised := map[string]bool{}
	crowdCleared := 0
	inPeak := map[string]bool{}
	for _, e := range evs {
		if e.Type != "delta" {
			continue
		}
		if e.SimTime >= "07:00:00" && e.SimTime < "09:00:00" {
			inPeak[e.SimTime] = true
		}
		for _, a := range e.Alerts {
			if a.Key == "alert.platform_crowded" {
				switch {
				case a.ClearedAt == "" && crowdedTrack(e, a.Params["track"]):
					crowdRaised[a.ID] = true
				case a.ClearedAt != "" && crowdRaised[a.ID]:
					crowdCleared++
				}
			}
		}
		for _, a := range e.Alerts {
			if a.Params["facility_id"] != "ESC-P2" {
				continue
			}
			if a.ClearedAt == "" && e.SimTime == "07:05:00" && facility(e, "out_of_service") {
				out = true
			}
			if a.ClearedAt == "07:12:00" && incidentCleared(e.Incidents) && facility(e, "in_service") {
				cleared = true
			}
		}
	}
	if !out || !cleared {
		t.Fatalf("ESC-P2 out of service at 07:05:00 = %v, cleared at 07:12:00 = %v", out, cleared)
	}
	if len(crowdRaised) == 0 || crowdCleared == 0 {
		t.Fatalf("crowded raises %d, clears %d; want at least one raise and its clear (SIM-14)", len(crowdRaised), crowdCleared)
	}
	t.Logf("crowded raises %d, clears %d", len(crowdRaised), crowdCleared)
	if len(inPeak) < 15*60 {
		t.Fatalf("%d simulated seconds inside 07:00-09:00, want >= 900", len(inPeak))
	}
}

// lineWatch is a concurrency-safe writer that signals when a written chunk contains want.
type lineWatch struct {
	want string
	seen chan struct{}
	once sync.Once
}

func (w *lineWatch) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.want) {
		w.once.Do(func() { close(w.seen) })
	}
	return len(p), nil
}

func TestSIM24_LiveStdoutFlushesDeltas(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	out := &lineWatch{want: `"type":"delta"`, seen: make(chan struct{})}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--stdout", "--start", "07:00:00", "--multiplier", "60"}, env(nil), out, io.Discard)
	}()
	select {
	case <-out.seen:
	case <-time.After(2 * time.Second):
		t.Error("no delta reached stdout within 2 s (before the first 5 s snapshot)")
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestRecordInterruptedKeepsExistingFixture(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.ndjson")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errb bytes.Buffer
	code := run(ctx, []string{"--record", path, "--fast", "--start", "07:00:00", "--until", "23:00:00"}, env(nil), &out, &errb)
	if code != exitFailure || !strings.Contains(errb.String(), "interrupted") {
		t.Fatalf("exit %d stderr %s, want %d naming the interruption", code, errb.String(), exitFailure)
	}
	if b, _ := os.ReadFile(path); string(b) != "old\n" {
		t.Fatalf("existing fixture replaced: %q", b)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("temp file left behind: %v", ents)
	}
}

func TestFastStartAtDayEndIsUsageError(t *testing.T) {
	for _, args := range [][]string{
		{"--stdout", "--fast", "--start", "23:59:59"},
		{"--stdout", "--fast", "--start", "08:00:00", "--until", "07:00:00"},
	} {
		code, _, stderr := runArgs(t, nil, args...)
		if code != exitUsage || !strings.Contains(stderr, "--until") || !strings.Contains(stderr, "--start") {
			t.Errorf("%v: exit %d stderr %q, want %d naming --until and --start", args, code, stderr, exitUsage)
		}
	}
}

func TestHelp(t *testing.T) {
	code, stdout, stderr := runArgs(t, nil, "--help")
	if code != exitSuccess || !strings.Contains(stderr, "-multiplier") || stdout != "" {
		t.Errorf("exit %d stdout %q stderr %q, want %d and only the flags on stderr", code, stdout, stderr, exitSuccess)
	}
}

var modeRE = regexp.MustCompile(`"mode":"([a-z]+)"`)

func clockModes(ndjson string) map[string]bool {
	out := map[string]bool{}
	for _, m := range modeRE.FindAllStringSubmatch(ndjson, -1) {
		out[m[1]] = true
	}
	return out
}

// Decision 111: real time unless a start is given; recordings and fast runs never read the clock.
func TestClockModeFromOptions(t *testing.T) {
	compose := map[string]string{"SIM_DAY_TYPE": "weekday", "SIM_MULTIPLIER": "5"}
	started := map[string]string{"SIM_DAY_TYPE": "weekday", "SIM_START_TIME": "07:00:00"}
	rec := filepath.Join(t.TempDir(), "x.ndjson")
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want string

		start string
	}{
		{"default", compose, []string{"--stdout"}, "realtime", ""},
		{"start flag", compose, []string{"--stdout", "--start", "07:00:00"}, "simulated", "07:00:00"},
		{"start env", started, []string{"--stdout"}, "simulated", "07:00:00"},
		{"fast", nil, []string{"--stdout", "--fast", "--until", "05:00:05"}, "simulated", "05:00:00"},
		{"record", nil, []string{"--record", rec, "--fast", "--until", "05:00:05"}, "recording", "05:00:00"},
		{"record live", nil, []string{"--record", rec}, "recording", "05:00:00"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if !slices.Contains(tc.args, "--fast") {
				cancel()
			}
			var out, errb bytes.Buffer
			if code := run(ctx, tc.args, env(tc.env), &out, &errb); code != 0 {
				t.Fatalf("exit %d: %s", code, errb.String())
			}
			events := out.String()
			if tc.args[0] == "--record" {
				b, err := os.ReadFile(rec)
				if err != nil {
					t.Fatal(err)
				}
				events = string(b)
			}
			if got := clockModes(events); len(got) != 1 || !got[tc.want] {
				t.Fatalf("clock modes %v, want %s", got, tc.want)
			}
			if !strings.Contains(errb.String(), `"clock":"`+tc.want+`"`) {
				t.Errorf("start log lacks the clock mode: %s", errb.String())
			}
			if tc.want == "realtime" && !strings.Contains(events, `"multiplier":1,`) {
				t.Errorf("real time not at 1x: %s", events)
			}
			if tc.start != "" && !strings.Contains(events, `"sim_time":"`+tc.start+`"`) {
				t.Errorf("no event at start %s: %.300s", tc.start, events)
			}
		})
	}
}
