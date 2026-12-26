package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/logging"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/world"
)

var epoch = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

// fakeClock is a manual test clock. The engine waits on one timer at a time, so each After
// supersedes the previous pending timer. Advance fires due timers in deadline order and, after
// each fire, waits until the engine has armed its next timer (or Run has returned).
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timer   *fakeTimer
	changed chan struct{}
	done    <-chan struct{}
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now, changed: make(chan struct{})}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d < 0 {
		d = 0
	}
	t := &fakeTimer{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timer = t
	close(c.changed)
	c.changed = make(chan struct{})
	return t.ch
}

// waitArmed blocks until a timer is pending; false when Run has returned.
func (c *fakeClock) waitArmed(t testing.TB) bool {
	t.Helper()
	for {
		c.mu.Lock()
		if c.timer != nil {
			c.mu.Unlock()
			return true
		}
		ch := c.changed
		c.mu.Unlock()
		select {
		case <-ch:
		case <-c.done:
			return false
		case <-time.After(5 * time.Second):
			t.Fatalf("fake clock: engine never armed a timer")
		}
	}
}

func (c *fakeClock) Advance(t testing.TB, d time.Duration) {
	t.Helper()
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		if !c.waitArmed(t) {
			c.mu.Lock()
			c.now = target
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		tm := c.timer
		if tm.at.After(target) {
			c.now = target
			c.mu.Unlock()
			return
		}
		c.now = tm.at
		c.timer = nil
		c.mu.Unlock()
		tm.ch <- tm.at
	}
}

type event struct {
	kind string
	body []byte
}

type memSink struct {
	mu     sync.Mutex
	events []event
	signal chan struct{}
}

func newMemSink() *memSink { return &memSink{signal: make(chan struct{}, 1)} }

func (s *memSink) Publish(kind string, body []byte) error {
	s.mu.Lock()
	s.events = append(s.events, event{kind, append([]byte(nil), body...)})
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
	return nil
}

func (s *memSink) all() []event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]event(nil), s.events...)
}

func (s *memSink) of(kind string) []event {
	var out []event
	for _, e := range s.all() {
		if e.kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (s *memSink) waitFor(t testing.TB, n int) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for len(s.all()) < n {
		select {
		case <-s.signal:
		case <-deadline:
			t.Fatalf("sink: waited for %d events, have %d", n, len(s.all()))
		}
	}
}

type hashSink struct {
	raw, stripped hash.Hash
	events        int
}

func newHashSink() *hashSink { return &hashSink{raw: sha256.New(), stripped: sha256.New()} }

func (s *hashSink) Publish(kind string, body []byte) error {
	s.events++
	line := append([]byte(kind+" "), body...)
	line = append(line, '\n')
	if _, err := s.raw.Write(line); err != nil {
		return err
	}
	_, err := s.stripped.Write(stripEmitted(line))
	return err
}

var emittedRE = regexp.MustCompile(`"emitted_at":"[^"]*"`)

func stripEmitted(b []byte) []byte { return emittedRE.ReplaceAll(b, []byte(`"emitted_at":""`)) }

func testParams(t testing.TB, start string, mult int) world.Params {
	t.Helper()
	a, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	tts := map[contracts.DayType][]simtime.T{}
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		tt, err := seed.Timetable(d)
		if err != nil {
			t.Fatalf("seed.Timetable(%s): %v", d, err)
		}
		tts[d] = tt
	}
	fs, err := seed.Facilities()
	if err != nil {
		t.Fatalf("seed.Facilities: %v", err)
	}
	return world.Params{
		Seed: 42, DayType: contracts.Weekday, Start: mustT(t, start), Multiplier: mult,
		A: a, Timetables: tts, Facilities: fs,
	}
}

func newWorld(t testing.TB, start string, mult int) *world.World {
	t.Helper()
	w, err := world.New(testParams(t, start, mult))
	if err != nil {
		t.Fatalf("world.New: %v", err)
	}
	return w
}

func mustT(t testing.TB, s string) simtime.T {
	t.Helper()
	v, err := simtime.Parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return v
}

func mustCmd(t testing.TB, js string) contracts.Command {
	t.Helper()
	var c contracts.Command
	if err := c.UnmarshalJSON([]byte(js)); err != nil {
		t.Fatalf("command %s: %v", js, err)
	}
	return c
}

const corr = "11111111-2222-4333-8444-555555555555"

func cmdJSON(name, extra string) string {
	s := `{"command":"` + name + `","correlation_id":"` + corr + `"`
	if extra != "" {
		s += "," + extra
	}
	return s + "}"
}

type harness struct {
	eng  *Engine
	clk  *fakeClock
	sink *memSink
	done chan error
	stop context.CancelFunc
}

// startFake runs an engine on a fake clock and waits for the initial snapshot.
func startFake(t *testing.T, start string, mult int, opt Options) *harness {
	t.Helper()
	return startWorld(t, newWorld(t, start, mult), newFakeClock(epoch), opt)
}

func startWorld(t *testing.T, w *world.World, clk *fakeClock, opt Options) *harness {
	t.Helper()
	sink := newMemSink()
	eng := New(w, clk, sink, opt)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	clk.done = finished
	go func() {
		done <- eng.Run(ctx)
		close(finished)
	}()
	sink.waitFor(t, 1)
	h := &harness{eng: eng, clk: clk, sink: sink, done: done, stop: cancel}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	})
	return h
}

func (h *harness) submit(t *testing.T, js string) world.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := h.eng.Submit(ctx, mustCmd(t, js))
	if err != nil {
		t.Fatalf("Submit %s: %v", js, err)
	}
	if r.Ack == nil {
		t.Fatalf("Submit %s rejected: %+v", js, r.Reject)
	}
	return r
}

type header struct {
	Type      string    `json:"type"`
	Seq       int64     `json:"seq"`
	SimTime   string    `json:"sim_time"`
	EmittedAt time.Time `json:"emitted_at"`
}

func head(t testing.TB, e event) header {
	t.Helper()
	var h header
	if err := json.Unmarshal(e.body, &h); err != nil {
		t.Fatalf("unmarshal %s: %v", e.body, err)
	}
	if h.Type != e.kind {
		t.Fatalf("kind %s, body type %s", e.kind, h.Type)
	}
	return h
}

func TestSIM02_SixtyTimes(t *testing.T) {
	h := startFake(t, "07:00:00", 60, Options{})
	for range 6000 {
		h.clk.Advance(t, 10*time.Millisecond)
	}
	n := len(h.sink.of("delta"))
	if n < 3528 || n > 3672 {
		t.Fatalf("deltas in 60 s at 60x = %d, want 3600 ± 2%%", n)
	}
}

func TestSIM02_RealClockShort(t *testing.T) {
	if testing.Short() {
		t.Skip("real clock")
	}
	sink := newMemSink()
	eng := New(newWorld(t, "07:00:00", 60), RealClock{}, sink, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := eng.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	n := len(sink.of("delta"))
	if n < 176 || n > 184 {
		t.Fatalf("deltas in 3 s at 60x = %d, want 180 ± 4", n)
	}
}

func TestSIM03_PauseTenSeconds(t *testing.T) {
	h := startFake(t, "07:00:00", 1, Options{})
	h.clk.Advance(t, 2*time.Second)
	h.submit(t, cmdJSON("pause", ""))
	before := h.sink.all()
	pausedAt := head(t, before[len(before)-1]).SimTime
	if pausedAt != "07:00:02" {
		t.Fatalf("paused at %s, want 07:00:02", pausedAt)
	}

	h.clk.Advance(t, 10*time.Second)
	during := h.sink.all()[len(before):]
	var snaps []event
	for _, e := range during {
		if e.kind == "delta" {
			t.Fatalf("delta while paused: %s", e.body)
		}
		snaps = append(snaps, e)
	}
	if len(snaps) != 2 {
		t.Fatalf("snapshots while paused = %d, want 2", len(snaps))
	}
	if !bytes.Equal(stripEmitted(snaps[0].body), stripEmitted(snaps[1].body)) {
		t.Fatalf("paused snapshots differ:\n%s\n%s", snaps[0].body, snaps[1].body)
	}

	h.submit(t, cmdJSON("resume", ""))
	n := len(h.sink.all())
	h.clk.Advance(t, time.Second)
	var next *header
	for _, e := range h.sink.all()[n:] {
		if e.kind == "delta" {
			hd := head(t, e)
			next = &hd
			break
		}
	}
	if next == nil || next.SimTime != "07:00:03" {
		t.Fatalf("first delta after resume = %+v, want sim_time 07:00:03", next)
	}
}

func TestSIM21_SnapshotEvery5s(t *testing.T) {
	for _, mult := range []int{1, 60} {
		t.Run(fmt.Sprintf("%dx", mult), func(t *testing.T) {
			h := startFake(t, "07:00:00", mult, Options{})
			for range 300 {
				h.clk.Advance(t, 100*time.Millisecond)
			}
			snaps := h.sink.of("snapshot")
			if len(snaps) != 7 {
				t.Fatalf("snapshots in 30 s = %d, want 7 (initial + 6)", len(snaps))
			}
			for i, s := range snaps {
				got := head(t, s).EmittedAt
				if want := epoch.Add(time.Duration(i) * 5 * time.Second); !got.Equal(want) {
					t.Fatalf("snapshot %d emitted_at %s, want %s", i, got, want)
				}
			}
		})
	}
}

func TestSIM20_DeltaPerTick(t *testing.T) {
	h := startFake(t, "07:00:00", 1, Options{})
	h.clk.Advance(t, 10*time.Second)
	deltas := h.sink.of("delta")
	if len(deltas) != 10 {
		t.Fatalf("deltas in 10 s at 1x = %d, want 10", len(deltas))
	}
	for i, d := range deltas {
		hd := head(t, d)
		if hd.Seq != int64(i+1) {
			t.Fatalf("delta %d seq %d, want %d", i, hd.Seq, i+1)
		}
	}
	if s := head(t, h.sink.of("snapshot")[0]); s.Seq != 0 {
		t.Fatalf("initial snapshot seq %d, want 0", s.Seq)
	}
}

func TestCommandDuringTickWait(t *testing.T) {
	h := startFake(t, "07:00:00", 1, Options{})
	h.clk.Advance(t, 300*time.Millisecond)
	r := h.submit(t, cmdJSON("set_speed", `"multiplier":2`))
	if now := h.clk.Now(); now.Sub(epoch) != 300*time.Millisecond {
		t.Fatalf("clock moved to %s before reply", now.Sub(epoch))
	}
	evs := h.sink.all()
	last := head(t, evs[len(evs)-1])
	if last.Type != "delta" || last.Seq != *r.Ack.Seq || last.SimTime != "07:00:00" {
		t.Fatalf("command delta not published before reply: last %+v, ack seq %d", last, *r.Ack.Seq)
	}
	if !last.EmittedAt.Equal(epoch.Add(300 * time.Millisecond)) {
		t.Fatalf("command delta emitted_at %s", last.EmittedAt)
	}
	// multiplier change re-bases at now: next tick at 0.3 s + 0.5 s.
	h.clk.Advance(t, 499*time.Millisecond)
	if n := len(h.sink.of("delta")); n != 1 {
		t.Fatalf("deltas before re-based tick = %d, want 1", n)
	}
	h.clk.Advance(t, time.Millisecond)
	if n := len(h.sink.of("delta")); n != 2 {
		t.Fatalf("deltas at re-based tick = %d, want 2", n)
	}
}

func TestSubmitNotRunning(t *testing.T) {
	eng := New(newWorld(t, "07:00:00", 1), newFakeClock(epoch), newMemSink(), Options{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := eng.Submit(ctx, mustCmd(t, cmdJSON("pause", ""))); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Submit before Run: err %v, want ErrNotRunning", err)
	}
}

func TestRunStopsAtUntil(t *testing.T) {
	sink := newMemSink()
	eng := New(newWorld(t, "07:00:00", 1), NewVirtualClock(epoch), sink, Options{Until: mustT(t, "07:00:10"), Fast: true})
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := sink.all()
	if n := len(sink.of("delta")); n != 10 {
		t.Fatalf("deltas = %d, want 10", n)
	}
	last := head(t, evs[len(evs)-1])
	if last.Type != "snapshot" || last.SimTime != "07:00:10" || last.Seq != 10 {
		t.Fatalf("final event %+v, want snapshot 07:00:10 seq 10", last)
	}
	if _, err := eng.Submit(context.Background(), mustCmd(t, cmdJSON("pause", ""))); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Submit after Run: err %v, want ErrNotRunning", err)
	}
}

func TestFastStopsAtEndOfDay(t *testing.T) {
	sink := newMemSink()
	eng := New(newWorld(t, "23:59:50", 1), NewVirtualClock(epoch), sink, Options{Fast: true})
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := sink.all()
	last := head(t, evs[len(evs)-1])
	if last.Type != "snapshot" || last.SimTime != "23:59:59" {
		t.Fatalf("final event %+v, want snapshot at 23:59:59", last)
	}
	if !strings.Contains(string(evs[len(evs)-1].body), `"paused":true`) {
		t.Fatalf("final snapshot not paused: %s", evs[len(evs)-1].body)
	}
}

// SIM-31: the api gets the past with every snapshot, also after a jump; a recording and --stdout never do.
func TestSIM31_HistoryOnSnapshotsOnly(t *testing.T) {
	for _, on := range []bool{true, false} {
		h := startFake(t, "07:00:00", 1, Options{NoHistory: !on})
		h.clk.Advance(t, 6*time.Second)
		h.submit(t, cmdJSON("jump", `"time":"08:00:00"`))
		events := h.sink.all()
		assertValid(t, events)
		if n := len(h.sink.of(KindSnapshot)); n != 3 {
			t.Fatalf("%d snapshots, want the first, the one after 5 s and the one of the jump", n)
		}
		for _, e := range events {
			var got struct{ History *contracts.History }
			if err := json.Unmarshal(e.body, &got); err != nil {
				t.Fatal(err)
			}
			if has := got.History != nil; has != (on && e.kind == KindSnapshot) {
				t.Fatalf("history %v, %s at %s: carried = %v", on, e.kind, head(t, e).SimTime, has)
			}
		}
	}
}

func TestVirtualClockSnapshotEveryFifthTick(t *testing.T) {
	sink := newMemSink()
	eng := New(newWorld(t, "07:00:00", 1), NewVirtualClock(epoch), sink, Options{Until: mustT(t, "07:00:20"), Fast: true})
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var kinds []string
	for _, e := range sink.all() {
		kinds = append(kinds, e.kind[:1])
	}
	want := "s" + strings.Repeat("ddddds", 4)
	if got := strings.Join(kinds, ""); got != want {
		t.Fatalf("event order %s, want %s", got, want)
	}
}

func loadPlat06(t testing.TB) []ScriptEntry {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "testdata", "plat06-script.json"))
	if err != nil {
		t.Fatalf("open script: %v", err)
	}
	defer f.Close()
	s, err := LoadScript(f)
	if err != nil {
		t.Fatalf("LoadScript: %v", err)
	}
	return s
}

func TestScriptAppliedAtTime(t *testing.T) {
	sink := newMemSink()
	opt := Options{Until: mustT(t, "07:05:01"), Fast: true, Script: loadPlat06(t)[:1]}
	eng := New(newWorld(t, "07:04:58", 1), NewVirtualClock(epoch), sink, opt)
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var seen []string
	for _, e := range sink.of("delta") {
		hd := head(t, e)
		seen = append(seen, hd.SimTime)
		if strings.Contains(string(e.body), `"inc-0001"`) && hd.SimTime != "07:05:00" {
			t.Fatalf("incident delta at %s, want 07:05:00", hd.SimTime)
		}
	}
	if got := strings.Join(seen, ","); got != "07:04:59,07:05:00,07:05:00,07:05:01" {
		t.Fatalf("delta times %s", got)
	}
}

func TestScriptAtStart(t *testing.T) {
	sink := newMemSink()
	opt := Options{Until: mustT(t, "07:05:01"), Fast: true, Script: loadPlat06(t)[:1]}
	eng := New(newWorld(t, "07:05:00", 1), NewVirtualClock(epoch), sink, opt)
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := sink.all()
	if evs[0].kind != "snapshot" || evs[1].kind != "delta" || !strings.Contains(string(evs[1].body), `"inc-0001"`) {
		t.Fatalf("start script entry not applied right after initial snapshot: %s", evs[1].body)
	}
}

func TestScriptBeforeStartFails(t *testing.T) {
	opt := Options{Fast: true, Script: loadPlat06(t)}
	eng := New(newWorld(t, "07:06:00", 1), NewVirtualClock(epoch), newMemSink(), opt)
	if err := eng.Run(context.Background()); err == nil {
		t.Fatal("Run with script entry before start: want error")
	}
}

func TestScriptRejectFailsRun(t *testing.T) {
	s, err := LoadScript(strings.NewReader(`[{"at":"07:00:01","command":` + cmdJSON("clear_incident", `"incident_id":"inc-9999"`) + `}]`))
	if err != nil {
		t.Fatalf("LoadScript: %v", err)
	}
	eng := New(newWorld(t, "07:00:00", 1), NewVirtualClock(epoch), newMemSink(), Options{Fast: true, Script: s})
	if err := eng.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "unknown_incident") {
		t.Fatalf("Run with rejected script command: err %v", err)
	}
}

func TestScriptRejectsPause(t *testing.T) {
	for _, name := range []string{"pause", "resume"} {
		_, err := LoadScript(strings.NewReader(`[{"at":"07:00:00","command":` + cmdJSON(name, "") + `}]`))
		if err == nil {
			t.Fatalf("LoadScript accepted %s", name)
		}
	}
}

func TestLoadScript(t *testing.T) {
	ok := `{"at":"07:00:00","command":` + cmdJSON("set_speed", `"multiplier":5`) + `}`
	tests := []struct {
		name, in string
		wantErr  string
	}{
		{"not array", `{}`, "script"},
		{"bad time", `[` + strings.Replace(ok, "07:00:00", "7:00", 1) + `]`, "entry 0"},
		{"before day", `[` + strings.Replace(ok, "07:00:00", "04:59:59", 1) + `]`, "entry 0"},
		{"bad command", `[` + ok + `,{"at":"07:00:01","command":{"command":"set_speed"}}]`, "entry 1"},
		{"unknown command", `[{"at":"07:00:01","command":{"command":"warp","correlation_id":"` + corr + `"}}]`, "entry 0"},
		{"extra field", `[{"at":"07:00:01","when":1,"command":` + cmdJSON("pause", "") + `}]`, "script"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadScript(strings.NewReader(tc.in))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err %v, want containing %q", err, tc.wantErr)
			}
		})
	}

	s, err := LoadScript(strings.NewReader(`[` + strings.Replace(ok, "07:00:00", "08:00:00", 1) + `,` + ok + `]`))
	if err != nil {
		t.Fatalf("LoadScript: %v", err)
	}
	if len(s) != 2 || s[0].At != mustT(t, "07:00:00") || s[1].At != mustT(t, "08:00:00") {
		t.Fatalf("script not sorted by at: %+v", s)
	}

	p := loadPlat06(t)
	if len(p) != 2 || p[0].At != mustT(t, "07:05:00") || p[1].At != mustT(t, "07:12:00") {
		t.Fatalf("plat06 script: %+v", p)
	}
}

func runDay(t *testing.T, ep time.Time) *hashSink {
	t.Helper()
	sink := newHashSink()
	opt := Options{Until: simtime.DayEnd, Fast: true, Script: loadPlat06(t)}
	eng := New(newWorld(t, "05:00:00", 1), NewVirtualClock(ep), sink, opt)
	if err := eng.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return sink
}

func TestNFR06_Determinism(t *testing.T) {
	start := time.Now()
	a := runDay(t, epoch)
	b := runDay(t, epoch)
	c := runDay(t, epoch.Add(36*time.Hour+123*time.Millisecond))
	t.Logf("3 full days in %s, %d events each", time.Since(start), a.events)

	if wantMin := int(simtime.DayEnd - simtime.DayStart); a.events < wantMin {
		t.Fatalf("events = %d, want > %d", a.events, wantMin)
	}
	if !bytes.Equal(a.raw.Sum(nil), b.raw.Sum(nil)) {
		t.Fatal("same seed, epoch and script: output bytes differ")
	}
	if bytes.Equal(a.raw.Sum(nil), c.raw.Sum(nil)) {
		t.Fatal("different epoch: raw bytes equal, emitted_at not from the clock")
	}
	if !bytes.Equal(a.stripped.Sum(nil), c.stripped.Sum(nil)) {
		t.Fatal("different epoch: output differs beyond emitted_at")
	}
}

func TestRebaseAfterJump(t *testing.T) {
	h := startFake(t, "07:00:00", 60, Options{})
	h.clk.Advance(t, 7*time.Millisecond)
	before := len(h.sink.of("delta"))
	h.submit(t, cmdJSON("jump", `"time":"12:00:00"`))
	afterJump := len(h.sink.of("delta"))
	if afterJump != before+1 {
		t.Fatalf("jump deltas = %d, want 1", afterJump-before)
	}
	h.clk.Advance(t, 10*time.Millisecond)
	if n := len(h.sink.of("delta")); n != afterJump {
		t.Fatalf("tick fired %d ms after jump, want one interval (16.7 ms)", 10)
	}
	h.clk.Advance(t, 7*time.Millisecond)
	if n := len(h.sink.of("delta")); n != afterJump+1 {
		t.Fatalf("deltas after one interval = %d, want exactly 1 more", n-afterJump)
	}
}

func TestStartedClosesAfterInitialSnapshot(t *testing.T) {
	clk := newFakeClock(epoch)
	sink := newMemSink()
	eng := New(newWorld(t, "07:00:00", 1), clk, sink, Options{})
	select {
	case <-eng.Started():
		t.Fatal("Started closed before Run")
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- eng.Run(ctx) }()
	select {
	case <-eng.Started():
	case <-time.After(5 * time.Second):
		t.Fatal("Started never closed")
	}
	if n := len(sink.all()); n < 1 {
		t.Fatalf("events at Started = %d, want initial snapshot published", n)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestVirtualClockRequiresFast(t *testing.T) {
	eng := New(newWorld(t, "07:00:00", 1), NewVirtualClock(epoch), newMemSink(), Options{})
	if err := eng.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Fast") {
		t.Fatalf("Run err = %v, want error mentioning Fast", err)
	}
}

func TestRequestSnapshotPublishesWithoutStepping(t *testing.T) {
	h := startFake(t, "07:00:00", 1, Options{})
	h.clk.Advance(t, 2*time.Second)
	if n := len(h.sink.all()); n != 3 {
		t.Fatalf("%d events after 2 s, want initial snapshot + 2 deltas", n)
	}
	h.eng.RequestSnapshot()
	h.sink.waitFor(t, 4)
	time.Sleep(20 * time.Millisecond)
	snaps, deltas := h.sink.of("snapshot"), h.sink.of("delta")
	if len(snaps) != 2 || len(deltas) != 2 {
		t.Fatalf("snapshots %d deltas %d, want 2 and 2 (no step)", len(snaps), len(deltas))
	}
	s, last := head(t, snaps[1]), head(t, deltas[1])
	if s.Seq != last.Seq || s.SimTime != last.SimTime || !s.EmittedAt.Equal(epoch.Add(2*time.Second)) {
		t.Fatalf("requested snapshot %+v, last delta %+v", s, last)
	}
	h.clk.Advance(t, 4900*time.Millisecond)
	if n := len(h.sink.of("snapshot")); n != 2 {
		t.Fatalf("%d snapshots 4.9 s after the requested one, want cadence rebased", n)
	}
	h.clk.Advance(t, 100*time.Millisecond)
	snaps = h.sink.of("snapshot")
	if len(snaps) != 3 || !head(t, snaps[2]).EmittedAt.Equal(epoch.Add(7*time.Second)) {
		t.Fatalf("next snapshot not 5 s after the requested one: %d snapshots", len(snaps))
	}
}

func TestRequestSnapshotBeforeRunCoalesces(t *testing.T) {
	clk, sink := newFakeClock(epoch), newMemSink()
	e := New(newWorld(t, "07:00:00", 1), clk, sink, Options{})
	e.RequestSnapshot()
	e.RequestSnapshot()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	clk.done = finished
	go func() { done <- e.Run(ctx); close(finished) }()
	sink.waitFor(t, 2)
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(sink.of("snapshot")); n != 2 {
		t.Fatalf("%d snapshots, want initial + one coalesced request", n)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestAcceptedCommandsLogged(t *testing.T) {
	var logs syncBuf
	h := startFake(t, "07:00:00", 1, Options{Logger: logging.New(&logs)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pause, err := h.eng.Submit(logging.WithRequestID(ctx, "req-1"), mustCmd(t, cmdJSON("pause", "")))
	if err != nil || pause.Ack == nil {
		t.Fatalf("pause: %+v %v", pause, err)
	}
	reset := h.submit(t, cmdJSON("reset", `"seed":7,"day_type":"weekend_holiday","time":"09:00:00","multiplier":5`))
	if r, err := h.eng.Submit(ctx, mustCmd(t, cmdJSON("set_speed", `"multiplier":99`))); err != nil || r.Reject == nil {
		t.Fatalf("set_speed 99: %+v %v", r, err)
	}

	var got []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if m["msg"] == "command accepted" {
			delete(m, "ts")
			got = append(got, m)
		}
	}
	want := []map[string]any{
		{"level": "INFO", "msg": "command accepted", "command": "pause", "seq": float64(*pause.Ack.Seq),
			"service": "simulator", "request_id": "req-1"},
		{"level": "INFO", "msg": "command accepted", "command": "reset", "seq": float64(*reset.Ack.Seq),
			"seed": float64(7), "day_type": "weekend_holiday", "sim_time": "09:00:00", "multiplier": float64(5),
			"service": "simulator"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("accepted command logs\n got %v\nwant %v", got, want)
	}
	if strings.Contains(logs.String(), corr) {
		t.Fatalf("log carries the correlation_id: %s", logs.String())
	}
}
