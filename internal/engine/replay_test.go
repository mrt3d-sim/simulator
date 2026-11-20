package engine

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
)

// consumer rebuilds the live state from a snapshot plus deltas, applying the stream rules a
// subscriber follows: items replace stored items by id (platforms by track), trains_removed
// drops trains, alerts and incidents with cleared_at leave the active set, departures append to
// the recent list keeping the last 10.
type consumer struct {
	ok         bool
	seq        int64
	simTime    string
	clock      contracts.Clock
	trains     map[string]contracts.Train
	platforms  map[contracts.Track]contracts.Platform
	facilities map[string]contracts.FacilityState
	alerts     map[string]contracts.Alert
	incidents  map[string]contracts.Incident
	recent     []contracts.Departure
}

func consumerFrom(s contracts.Snapshot) consumer {
	c := consumer{
		ok: true, seq: s.Seq, simTime: s.SimTime, clock: s.Clock,
		trains:     map[string]contracts.Train{},
		platforms:  map[contracts.Track]contracts.Platform{},
		facilities: map[string]contracts.FacilityState{},
		alerts:     map[string]contracts.Alert{},
		incidents:  map[string]contracts.Incident{},
		recent:     append([]contracts.Departure{}, s.RecentDepartures...),
	}
	for _, t := range s.Trains {
		c.trains[t.Id] = t
	}
	for _, p := range s.Platforms {
		c.platforms[p.Track] = p
	}
	for _, f := range s.Facilities {
		c.facilities[f.Id] = f
	}
	for _, a := range s.Alerts {
		c.alerts[a.Id] = a
	}
	for _, in := range s.Incidents {
		c.incidents[in.Id] = in
	}
	return c
}

func (c *consumer) apply(d contracts.Delta) {
	c.seq, c.simTime = d.Seq, d.SimTime
	if d.Clock != nil {
		c.clock = *d.Clock
	}
	for _, t := range deref(d.Trains) {
		c.trains[t.Id] = t
	}
	for _, id := range deref(d.TrainsRemoved) {
		delete(c.trains, id)
	}
	for _, p := range deref(d.Platforms) {
		c.platforms[p.Track] = p
	}
	for _, f := range deref(d.Facilities) {
		c.facilities[f.Id] = f
	}
	for _, a := range deref(d.Alerts) {
		if a.ClearedAt != nil {
			delete(c.alerts, a.Id)
		} else {
			c.alerts[a.Id] = a
		}
	}
	for _, in := range deref(d.Incidents) {
		if in.ClearedAt != nil {
			delete(c.incidents, in.Id)
		} else {
			c.incidents[in.Id] = in
		}
	}
	c.recent = append(c.recent, deref(d.Departures)...)
	if len(c.recent) > 10 {
		c.recent = c.recent[len(c.recent)-10:]
	}
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}

func (c consumer) canon(t testing.TB, withRecent bool) []byte {
	t.Helper()
	m := map[string]any{
		"seq": c.seq, "sim_time": c.simTime, "clock": c.clock, "trains": c.trains,
		"platforms": c.platforms, "facilities": c.facilities, "alerts": c.alerts,
		"incidents": c.incidents,
	}
	if withRecent {
		m["recent"] = c.recent
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal consumer state: %v", err)
	}
	return b
}

// replay checks a published stream: deltas carry contiguous seq after the initial snapshot, and
// every snapshot equals the state a consumer rebuilt from the previous snapshot and the deltas
// since. A rebuild delta (seq in rebuilds) must be followed at once by a resync snapshot, which
// is compared without recent_departures: a delta cannot replace that list. It returns the number
// of snapshots compared.
func replay(t *testing.T, events []event, rebuilds map[int64]bool) int {
	t.Helper()
	var c consumer
	compared := 0
	for i, e := range events {
		if e.kind == KindDelta && i > 0 && events[i-1].kind == KindDelta && rebuilds[c.seq] {
			t.Fatalf("event %d: rebuild delta seq %d not followed by a snapshot", i, c.seq)
		}
		switch e.kind {
		case KindSnapshot:
			var s contracts.Snapshot
			if err := json.Unmarshal(e.body, &s); err != nil {
				t.Fatalf("event %d: unmarshal snapshot: %v", i, err)
			}
			want := consumerFrom(s)
			if c.ok {
				full := !rebuilds[s.Seq] || events[i-1].kind != KindDelta
				if got, exp := c.canon(t, full), want.canon(t, full); !bytes.Equal(got, exp) {
					t.Fatalf("event %d: snapshot seq %d sim_time %s differs from replayed state\nsnapshot: %s\nreplayed: %s",
						i, s.Seq, s.SimTime, exp, got)
				}
				compared++
			}
			c = want
		case KindDelta:
			var d contracts.Delta
			if err := json.Unmarshal(e.body, &d); err != nil {
				t.Fatalf("event %d: unmarshal delta: %v", i, err)
			}
			if !c.ok {
				t.Fatalf("event %d: delta before the first snapshot", i)
			}
			if d.Seq != c.seq+1 {
				t.Fatalf("event %d: delta seq %d after %d", i, d.Seq, c.seq)
			}
			c.apply(d)
		}
	}
	return compared
}

// TestSIM20_ReplayMatchesSnapshots replays the stream across ticks, incidents and every rebuild
// command (jump forward, back and onto a departure second, set_day_type, reset) through end of
// day, and requires each snapshot to equal the replayed state.
func TestSIM20_ReplayMatchesSnapshots(t *testing.T) {
	const mult = 60
	h := startFake(t, "07:00:00", mult, Options{})
	sim := func(seconds int) { h.clk.Advance(t, time.Duration(seconds)*time.Second/mult) }
	rebuilds := map[int64]bool{}
	rebuild := func(js string) {
		t.Helper()
		r := h.submit(t, js)
		rebuilds[r.Delta.Seq] = true
		if r.Delta.Departures != nil {
			t.Errorf("%s: rebuild delta re-emits departures %+v", js, *r.Delta.Departures)
		}
	}

	sim(120)
	h.submit(t, cmdJSON("inject_incident", `"incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`))
	h.submit(t, cmdJSON("inject_incident", `"incident":{"type":"train_delay","delay_minutes":5}`))
	sim(400)
	h.submit(t, cmdJSON("clear_incident", `"incident_id":"inc-0001"`))
	sim(30)
	rebuild(cmdJSON("jump", `"time":"08:00:00"`))
	sim(30)
	rebuild(cmdJSON("jump", `"time":"07:00:30"`))
	sim(40)
	rebuild(cmdJSON("jump", `"time":"07:01:10"`))
	rebuild(cmdJSON("jump", `"time":"07:01:10"`))
	sim(20)
	rebuild(cmdJSON("set_day_type", `"day_type":"weekend_holiday"`))
	sim(100)
	rebuild(cmdJSON("reset", `"seed":7,"day_type":"weekday","time":"09:00:00","multiplier":60`))
	sim(400)
	rebuild(cmdJSON("jump", `"time":"23:59:30"`))
	sim(60)
	h.clk.Advance(t, 11*time.Second)

	if n := replay(t, h.sink.all(), rebuilds); n < 10 {
		t.Fatalf("compared %d snapshots, want at least 10", n)
	}
}
