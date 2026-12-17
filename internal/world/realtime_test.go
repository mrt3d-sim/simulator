package world

import (
	"reflect"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// wall is a settable wall clock for real-time worlds.
type wall struct{ t time.Time }

func (c *wall) now() time.Time { return c.t }

func at(t testing.TB, rfc3339 string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func modeWorld(t testing.TB, mode contracts.ClockMode, c *wall) *World {
	t.Helper()
	p := testParams(t, contracts.Weekday, "07:00:00")
	p.Mode = mode
	if c != nil {
		p.WallClock = c.now
	}
	w, err := New(p)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

func assertClosed(t *testing.T, w *World) {
	t.Helper()
	s := w.Snapshot()
	if len(s.Trains) != 0 {
		t.Fatalf("%s: closed station has trains %+v", w.Now(), s.Trains)
	}
	for _, p := range s.Platforms {
		if p.NextDeparture != nil || p.Waiting != 0 || p.Occupancy != 0 {
			t.Fatalf("%s: closed platform %+v", w.Now(), p)
		}
	}
}

// Decision 111: the start follows the WIB wall clock whatever the host timezone, and the
// configured start, day type and multiplier do not override it.
func TestRealtimeStartFollowsWIB(t *testing.T) {
	tests := []struct {
		wall, sim string
		day       contracts.DayType
	}{
		{"2026-12-17T00:30:15Z", "07:30:15", contracts.Weekday},
		{"2026-12-16T16:30:15-08:00", "07:30:15", contracts.Weekday},
		{"2026-12-18T16:59:59Z", "23:59:59", contracts.Weekday},
		{"2026-12-18T17:00:00Z", "00:00:00", contracts.WeekendHoliday},
		{"2026-12-20T16:59:59Z", "23:59:59", contracts.WeekendHoliday},
		{"2026-12-20T17:00:00Z", "00:00:00", contracts.Weekday},
	}
	for _, tc := range tests {
		t.Run(tc.wall, func(t *testing.T) {
			p := testParams(t, contracts.Weekday, "09:00:00")
			p.DayType, p.Multiplier, p.Mode = contracts.WeekendHoliday, 10, contracts.Realtime
			p.WallClock = (&wall{at(t, tc.wall)}).now
			w, err := New(p)
			if err != nil {
				t.Fatal(err)
			}
			c := w.Clock()
			if w.Now().String() != tc.sim || c.DayType != tc.day || c.Multiplier != 1 || c.Paused || *c.Mode != contracts.Realtime {
				t.Fatalf("%s %+v mode %s, want %s %s realtime 1x", w.Now(), c, *c.Mode, tc.sim, tc.day)
			}
		})
	}
}

func TestRealtimeNeedsWallClock(t *testing.T) {
	p := testParams(t, contracts.Weekday, "07:00:00")
	p.Mode = contracts.Realtime
	if _, err := New(p); err == nil {
		t.Fatal("New accepted realtime without a wall clock")
	}
}

func TestStationClosedOutsideOperatingHours(t *testing.T) {
	w := modeWorld(t, contracts.Realtime, &wall{at(t, "2026-12-16T17:00:00Z")})
	for w.Now() < simtime.DayStart-1 {
		assertClosed(t, w)
		w.Step()
	}
	assertClosed(t, w)
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":5}`, contracts.ReasonKeyNoUpcomingDeparture)

	w.Step()
	opened := w.Snapshot()
	opened.Seq = 0
	fresh := modeWorld(t, contracts.Realtime, &wall{at(t, "2026-12-16T22:00:00Z")}).Snapshot()
	if !reflect.DeepEqual(opened, fresh) {
		t.Fatalf("05:00:00 reached from midnight differs from a start at 05:00:00\n%+v\n%+v", opened, fresh)
	}

	for _, last := range []string{"2026-12-17T16:59:00Z", "2026-12-19T16:59:00Z"} {
		assertClosed(t, modeWorld(t, contracts.Realtime, &wall{at(t, last)}))
	}
}

func TestClockModeTransitions(t *testing.T) {
	const reset = `"command":"reset","seed":7,"day_type":"weekday","time":"10:00:00","multiplier":1`
	tests := []struct {
		name string
		cmds []string
		want contracts.ClockMode
	}{
		{"pause", []string{`"command":"pause"`}, contracts.Simulated},
		{"pause then resume", []string{`"command":"pause"`, `"command":"resume"`}, contracts.Simulated},
		{"jump", []string{`"command":"jump","time":"08:00:00"`}, contracts.Simulated},
		{"set_day_type", []string{`"command":"set_day_type","day_type":"weekday"`}, contracts.Simulated},
		{"reset", []string{reset}, contracts.Simulated},
		{"speed up", []string{`"command":"set_speed","multiplier":2`}, contracts.Simulated},
		{"speed up then 1x", []string{`"command":"set_speed","multiplier":2`, `"command":"set_speed","multiplier":1`}, contracts.Simulated},
		{"1x alone", []string{`"command":"set_speed","multiplier":1`}, contracts.Realtime},
		{"resume alone", []string{`"command":"resume"`}, contracts.Realtime},
		{"incident", []string{`"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`,
			`"command":"clear_incident","incident_id":"inc-0001"`}, contracts.Realtime},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			live := modeWorld(t, contracts.Realtime, &wall{at(t, "2026-12-17T00:30:00Z")})
			rec := modeWorld(t, contracts.Recording, nil)
			for _, c := range tc.cmds {
				mustAck(t, live, c)
				mustAck(t, rec, c)
			}
			if got := *live.Snapshot().Clock.Mode; got != tc.want {
				t.Errorf("realtime -> %s, want %s", got, tc.want)
			}
			if got := *rec.Snapshot().Clock.Mode; got != contracts.Recording {
				t.Errorf("recording -> %s", got)
			}
		})
	}
	w := modeWorld(t, contracts.Realtime, &wall{at(t, "2026-12-17T00:30:00Z")})
	mustReject(t, w, `"command":"set_speed","multiplier":61`, contracts.ReasonKeySpeedOutOfRange)
	mustReject(t, w, `"command":"jump","time":"04:00:00"`, contracts.ReasonKeyTimeOutOfRange)
	mustReject(t, modeWorld(t, contracts.Recording, nil), `"command":"return_to_realtime"`, contracts.ReasonKeyInvalidRequest)
}

func TestReturnToRealtime(t *testing.T) {
	c := &wall{at(t, "2026-12-17T00:30:00Z")}
	w := modeWorld(t, contracts.Realtime, c)
	const outage = `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`
	mustAck(t, w, outage)
	before := w.Snapshot()
	mustAck(t, w, `"command":"return_to_realtime"`)
	after := w.Snapshot()
	before.Seq, after.Seq = 0, 0
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("already in real time: state changed\n%+v\n%+v", before, after)
	}

	mustAck(t, w, `"command":"reset","seed":7,"day_type":"weekday","time":"17:30:00","multiplier":60`)
	mustAck(t, w, outage)
	mustAck(t, w, `"command":"pause"`)
	c.t = at(t, "2026-12-19T03:00:00Z")
	r := mustAck(t, w, `"command":"return_to_realtime"`)
	if r.Ack.Command != contracts.CommandNameReturnToRealtime {
		t.Fatalf("ack %+v", *r.Ack)
	}
	if in := deltaIncidents(r.Delta); len(in) != 1 || in[0].ClearedAt == nil {
		t.Fatalf("incident not cleared: %+v", in)
	}
	p := testParams(t, contracts.Weekday, "07:00:00")
	p.Seed, p.Mode, p.WallClock = 7, contracts.Realtime, c.now
	fresh, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	got, want := w.Snapshot(), fresh.Snapshot()
	got.Seq, got.Alerts, want.Alerts = 0, nil, nil // alert ids keep counting for the process life
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("returned world differs from a fresh real-time start\n%+v\n%+v", got, want)
	}
}

func TestResyncTakesWallTimeAndDayType(t *testing.T) {
	c := &wall{at(t, "2026-12-18T16:59:59Z")}
	w := modeWorld(t, contracts.Realtime, c)
	c.t = c.t.Add(time.Second)
	d := w.Resync()
	if d.Seq != 1 || d.SimTime != "00:00:00" || d.Clock == nil || d.Clock.DayType != contracts.WeekendHoliday || d.Clock.Paused {
		t.Fatalf("resync delta %+v", d)
	}
	assertClosed(t, w)
}
