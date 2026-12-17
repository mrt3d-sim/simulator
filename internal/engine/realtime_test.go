package engine

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/schema"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/testenv"
	"github.com/mrt3d-sim/simulator/internal/world"
)

// sleep moves the wall clock by d (negative steps it back) without running the ticks in between,
// as a laptop sleep does, then fires the pending timer and waits for the engine to settle.
func (c *fakeClock) sleep(t testing.TB, d time.Duration) {
	t.Helper()
	c.waitArmed(t)
	c.mu.Lock()
	c.now = c.now.Add(d)
	tm := c.timer
	c.timer = nil
	now := c.now
	c.mu.Unlock()
	tm.ch <- now
	c.waitArmed(t)
}

func startRealtime(t *testing.T, wallUTC string) *harness {
	t.Helper()
	now, err := time.Parse(time.RFC3339Nano, wallUTC)
	if err != nil {
		t.Fatal(err)
	}
	clk := newFakeClock(now)
	p := testParams(t, "07:00:00", 1)
	p.Mode, p.WallClock = contracts.Realtime, clk.Now
	w, err := world.New(p)
	if err != nil {
		t.Fatal(err)
	}
	return startWorld(t, w, clk, Options{})
}

type clocked struct {
	header
	Clock *contracts.Clock `json:"clock"`
}

func decodeClocked(t testing.TB, e event) clocked {
	t.Helper()
	var c clocked
	if err := json.Unmarshal(e.body, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// assertOnWall requires every event to carry the WIB second it was emitted in.
func assertOnWall(t *testing.T, events []event) {
	t.Helper()
	for i, e := range events {
		h := head(t, e)
		if want, _ := simtime.FromWall(h.EmittedAt); h.SimTime != want.String() {
			t.Fatalf("event %d %s: sim_time %s emitted at WIB %s", i, e.kind, h.SimTime, want)
		}
	}
}

func assertValid(t *testing.T, events []event) {
	t.Helper()
	v, err := schema.Load(testenv.ContractsDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if err := v.Event(e.body); err != nil {
			t.Fatalf("invalid event: %v: %s", err, e.body)
		}
	}
}

func TestRealtimeTicksAlignedToWallSeconds(t *testing.T) {
	h := startRealtime(t, "2026-12-17T00:30:00.4Z")
	h.clk.Advance(t, 10*time.Second)
	deltas := h.sink.of(KindDelta)
	if len(deltas) != 10 {
		t.Fatalf("%d deltas in 10 s, want 10", len(deltas))
	}
	if got := head(t, deltas[0]); got.SimTime != "07:30:01" || got.EmittedAt.Nanosecond() != 0 {
		t.Fatalf("first tick %+v, want 07:30:01 on the second", got)
	}
	assertOnWall(t, h.sink.all())
}

// Friday 23:59:57 to Saturday 00:00:03 WIB: no pause, new day type, rebuild delta then snapshot.
func TestRealtimeMidnightRollover(t *testing.T) {
	h := startRealtime(t, "2026-12-18T16:59:57Z")
	h.clk.Advance(t, 6*time.Second)
	events := h.sink.all()
	assertOnWall(t, events)
	assertValid(t, events)
	rolled := -1
	for i, e := range events {
		if c := decodeClocked(t, e); c.Type == KindDelta && c.SimTime == "00:00:00" {
			rolled = i
			if c.Clock == nil || c.Clock.DayType != contracts.WeekendHoliday || c.Clock.Paused || *c.Clock.Mode != contracts.Realtime {
				t.Fatalf("rollover clock %+v", c.Clock)
			}
		}
	}
	if rolled < 0 || events[rolled+1].kind != KindSnapshot {
		t.Fatalf("no 00:00:00 rollover delta followed by a snapshot (index %d)", rolled)
	}
	if n := len(h.sink.of(KindDelta)); n != 6 {
		t.Fatalf("%d deltas over midnight, want 6", n)
	}
	replay(t, events, map[int64]bool{head(t, events[rolled]).Seq: true})
}

func TestRealtimeResyncAfterWallGap(t *testing.T) {
	tests := []struct {
		name  string
		start string
		gap   time.Duration
		sim   string
		day   contracts.DayType
	}{
		{"laptop sleep", "2026-12-17T00:30:00Z", 3*time.Hour + 250*time.Millisecond, "10:30:00", contracts.Weekday},
		{"sleep over midnight", "2026-12-18T15:00:00Z", 10 * time.Hour, "08:00:00", contracts.WeekendHoliday},
		{"sleep of exactly one day", "2026-12-18T01:00:00Z", 24 * time.Hour, "08:00:00", contracts.WeekendHoliday},
		{"clock stepped back", "2026-12-17T00:30:00Z", -time.Hour, "06:30:00", contracts.Weekday},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := startRealtime(t, tc.start)
			h.clk.Advance(t, 2*time.Second)
			h.clk.sleep(t, tc.gap-2*time.Second)
			evs := h.sink.all()
			last := decodeClocked(t, evs[len(evs)-1])
			if last.Type != KindSnapshot || last.SimTime != tc.sim || last.Clock.DayType != tc.day || *last.Clock.Mode != contracts.Realtime {
				t.Fatalf("after gap: %+v clock %+v, want snapshot %s %s", last.header, last.Clock, tc.sim, tc.day)
			}
			if len(h.sink.of(KindDelta)) > 2+maxCatchUp+1 {
				t.Fatalf("%d deltas: the gap was replayed", len(h.sink.of(KindDelta)))
			}
			h.clk.Advance(t, 5*time.Second)
			next := h.sink.all()[len(evs):]
			if len(next) < 5 {
				t.Fatalf("%d events in 5 s after the gap", len(next))
			}
			assertOnWall(t, next)
		})
	}
}

func TestRealtimeShortStallCatchesUp(t *testing.T) {
	h := startRealtime(t, "2026-12-17T00:30:00Z")
	h.clk.sleep(t, 3*time.Second)
	if d := h.sink.of(KindDelta); len(d) != 3 || head(t, d[2]).SimTime != "07:30:03" || len(h.sink.of(KindSnapshot)) != 1 {
		t.Fatalf("%d deltas, %d snapshots; want 3 catch-up ticks and no rebuild", len(d), len(h.sink.of(KindSnapshot)))
	}
}

func TestReturnToRealtimeRebuildsAndRealigns(t *testing.T) {
	h := startRealtime(t, "2026-12-17T00:30:00.3Z")
	back := cmdJSON("return_to_realtime", "")
	h.submit(t, back)
	if n := len(h.sink.of(KindSnapshot)); n != 1 {
		t.Fatalf("%d snapshots: return_to_realtime in real time must have no effect", n)
	}
	h.submit(t, cmdJSON("jump", `"time":"18:00:00"`))
	h.submit(t, cmdJSON("set_speed", `"multiplier":60`))
	h.clk.Advance(t, 2500*time.Millisecond)
	h.submit(t, cmdJSON("pause", ""))
	h.clk.Advance(t, 2*time.Second)
	n := len(h.sink.all())
	h.submit(t, back)
	h.clk.Advance(t, 3*time.Second)
	evs := h.sink.all()[n:]
	if evs[0].kind != KindDelta || evs[1].kind != KindSnapshot {
		t.Fatalf("return_to_realtime published %s, %s; want delta, snapshot", evs[0].kind, evs[1].kind)
	}
	assertOnWall(t, evs)
	if len(evs) != 5 {
		t.Fatalf("%d events, want delta, snapshot and 3 ticks", len(evs))
	}
}
