package world

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// watcher counts from the messages alone, as a page does (dashboard src/occupancy/occupancy.ts), on
// a time line that goes on past midnight.
type watcher struct {
	dwell   simtime.T
	started bool
	now     simtime.T
	occ     [tracks]int
	pct     [tracks]map[simtime.T]int
	stops   []watchedStop
	ended   []ended
}

type watchedStop struct {
	contracts.Stop
	left simtime.T
}

func watch(w *World) *watcher {
	c := &watcher{dwell: simtime.T(w.p.A.DwellS.Value)}
	for k := range c.pct {
		c.pct[k] = map[simtime.T]int{}
	}
	s := w.Snapshot()
	c.see(s.SimTime, s.Trains, s.Platforms, nil, nil)
	return c
}

func (c *watcher) delta(d contracts.Delta) {
	c.see(d.SimTime, deref(d.Trains), deref(d.Platforms), deref(d.Departures), deref(d.Incidents))
}

func (c *watcher) see(at contracts.SimTime, trains []contracts.Train, platforms []contracts.Platform, deps []contracts.Departure, incidents []contracts.Incident) {
	t := must(simtime.Parse(at))
	for c.now-t > day/2 {
		t += day
	}
	c.now = t
	for _, p := range platforms {
		c.occ[p.Track-1] = int(math.Round(float64(p.Occupancy) * 100))
	}
	if t%sampleS == 0 {
		for k := range c.pct {
			c.pct[k][t] = c.occ[k]
		}
	}
	for _, tr := range trains {
		switch tr.State {
		case contracts.DoorsOpen, contracts.Boarding, contracts.DoorsClosed:
			if c.stop(tr.Id, tr.ScheduledDeparture) != nil {
				continue
			}
			arrived := t
			if !c.started {
				arrived = min(t, must(simtime.Parse(tr.ScheduledDeparture))+simtime.T(tr.DelayS)-c.dwell)
			}
			c.stops = append(c.stops, watchedStop{contracts.Stop{
				TrainId: tr.Id, Track: tr.Track, Scheduled: tr.ScheduledDeparture, Arrived: (arrived % day).String()}, math.MaxInt32})
		}
	}
	for _, d := range deps {
		s := c.stop(d.TrainId, d.Scheduled)
		s.Actual, s.left = new(d.Actual), t
	}
	for _, in := range incidents {
		if in.ClearedAt != nil {
			c.ended = append(c.ended, ended{in, t})
		}
	}
	c.started = true
}

// stop finds the current stop of a train; a trainset comes back with another scheduled departure.
func (c *watcher) stop(id contracts.TrainId, scheduled contracts.SimTime) *watchedStop {
	for i := range slices.Backward(c.stops) {
		if c.stops[i].TrainId == id && c.stops[i].Scheduled == scheduled {
			return &c.stops[i]
		}
	}
	return nil
}

func (c *watcher) history() contracts.History {
	from := (c.now + day - historyS) / sampleS * sampleS
	h := contracts.History{From: (from % day).String(), Stops: []contracts.Stop{}, Incidents: []contracts.Incident{}}
	from -= day
	for k := range c.pct {
		p := contracts.PlatformHistory{Track: k + 1}
		for t := from; t <= c.now; t += sampleS {
			p.OccupancyPct = append(p.OccupancyPct, c.pct[k][t])
		}
		h.Platforms = append(h.Platforms, p)
	}
	for _, s := range c.stops {
		if s.left >= from {
			h.Stops = append(h.Stops, s.Stop)
		}
	}
	for _, e := range c.ended {
		if e.at >= from {
			h.Incidents = append(h.Incidents, e.in)
		}
	}
	return h
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func assertHistory(t testing.TB, w *World, want contracts.History) {
	t.Helper()
	got := w.History()
	order := func(a, b contracts.Stop) int { return strings.Compare(a.Scheduled+a.TrainId, b.Scheduled+b.TrainId) }
	slices.SortFunc(got.Stops, order)
	slices.SortFunc(want.Stops, order)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: history differs from what a watcher counted\n got %s\nwant %s", w.Now(), dump(t, got), dump(t, want))
	}
}

func dump(t testing.TB, h contracts.History) string {
	t.Helper()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runWatched steps w to end, applying each command at its time, and compares every step-th second.
func runWatched(t testing.TB, w *World, c *watcher, end simtime.T, step int, cmds map[string]string) {
	t.Helper()
	for n := 0; w.Now() < end; n++ {
		if body, ok := cmds[w.Now().String()]; ok {
			c.delta(*mustAck(t, w, body).Delta)
		}
		c.delta(w.Step())
		if n%step == 0 {
			assertHistory(t, w, c.history())
		}
	}
	assertHistory(t, w, c.history())
}

const outageP2 = `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`

func TestSIM31_HistoryIsWhatAWatcherCounted(t *testing.T) {
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		t.Run(string(d), func(t *testing.T) {
			w := newWorld(t, d, "05:00:00")
			c := watch(w)
			assertHistory(t, w, c.history())
			runWatched(t, w, c, simtime.DayEnd, 977, map[string]string{
				"07:03:20": outageP2,
				"07:21:07": `"command":"clear_incident","incident_id":"inc-0001"`,
				"08:10:00": `"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":9}`,
				"08:12:11": `"command":"set_speed","multiplier":60`,
				"08:30:01": `"command":"pause"`,
				"12:00:00": outageP2,
				"16:59:59": `"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":3}`,
			})
			h := w.History()
			if n := len(h.Platforms[0].OccupancyPct); h.From != "22:09:45" || n != historyS/sampleS+1 {
				t.Fatalf("%d numbers from %s", n, h.From)
			}
		})
	}
}

// After a jump, a reset or another day type the history is the one of the new day from its opening
// on, and nothing of the day that was left.
func TestSIM31_HistoryAfterRebuild(t *testing.T) {
	watched := func(seed int64, d contracts.DayType, at string) contracts.History {
		p := testParams(t, d, "05:00:00")
		p.Seed = seed
		w, err := New(p)
		if err != nil {
			t.Fatal(err)
		}
		c := watch(w)
		for w.Now() < mustT(t, at) {
			c.delta(w.Step())
		}
		return c.history()
	}
	w := newWorld(t, contracts.Weekday, "09:00:00")
	mustAck(t, w, outageP2)
	runUntil(w, mustT(t, "09:04:00"))
	mustAck(t, w, `"command":"clear_incident","incident_id":"inc-0001"`)
	for _, tc := range []struct {
		cmd, at string
		seed    int64
		day     contracts.DayType
	}{
		{`"command":"jump","time":"07:20:07"`, "07:20:07", testSeed, contracts.Weekday},
		{`"command":"jump","time":"18:01:00"`, "18:01:00", testSeed, contracts.Weekday},
		{`"command":"set_day_type","day_type":"weekend_holiday"`, "18:01:00", testSeed, contracts.WeekendHoliday},
		{`"command":"reset","seed":7,"day_type":"weekday","time":"07:35:00","multiplier":1`, "07:35:00", 7, contracts.Weekday},
		{`"command":"jump","time":"05:00:00"`, "05:00:00", 7, contracts.Weekday},
	} {
		mustAck(t, w, tc.cmd)
		assertHistory(t, w, watched(tc.seed, tc.day, tc.at))
	}
}

func TestSIM31_HistoryOverMidnight(t *testing.T) {
	const friday, midnight = "2026-12-17T22:00:00Z", "2026-12-18T17:00:00Z" // 05:00 and 00:00 WIB
	clk := &wall{at(t, friday)}
	w := modeWorld(t, contracts.Realtime, clk)
	c := watch(w)
	runWatched(t, w, c, simtime.DayEnd, 5000, map[string]string{
		"12:00:00": outageP2,
		"12:10:00": `"command":"clear_incident","incident_id":"inc-0001"`,
		"22:20:00": outageP2,
		"22:40:10": `"command":"clear_incident","incident_id":"inc-0002"`,
		"23:10:00": outageP2,
	})
	clk.t = at(t, midnight)
	c.delta(w.Resync())
	assertHistory(t, w, c.history())
	if h := w.History(); h.From != "22:10:00" || len(h.Stops) == 0 || len(h.Incidents) != 2 || *h.Incidents[1].ClearedAt != "00:00:00" {
		t.Fatalf("the evening before is not in the history at midnight: %s", dump(t, h))
	}
	if n := len(w.past.ended); n != 2 {
		t.Fatalf("%d ended incidents remembered at midnight, want the two that a chart can still show", n)
	}
	runWatched(t, w, c, mustT(t, "01:55:00"), 400, nil)
	if h := w.History(); len(h.Stops) != 0 || len(h.Incidents) != 0 {
		t.Fatalf("01:55 still knows yesterday: %s", dump(t, h))
	}

	// Friday is a weekday, Saturday is not: a start after midnight knows Friday's evening.
	quiet := modeWorld(t, contracts.Realtime, &wall{at(t, friday)})
	seen := watch(quiet)
	for quiet.Now() < simtime.DayEnd {
		seen.delta(quiet.Step())
	}
	clk = &wall{at(t, midnight).Add(30 * time.Minute)}
	late := modeWorld(t, contracts.Realtime, clk)
	seen.see("00:30:00", nil, late.Snapshot().Platforms, nil, nil)
	assertHistory(t, late, seen.history())
}

// An incident that is active when somebody returns to real time stays in the day that is left.
func TestSIM31_HistoryAfterReturnToRealtime(t *testing.T) {
	w := modeWorld(t, contracts.Realtime, &wall{at(t, "2026-12-18T01:00:00Z")}) // 08:00 WIB
	want := w.History()
	for _, cmd := range []string{`"command":"jump","time":"07:20:07"`, outageP2, `"command":"return_to_realtime"`} {
		mustAck(t, w, cmd)
	}
	if got := w.History(); !reflect.DeepEqual(got, want) {
		t.Fatalf("back in real time\n got %s\nwant %s", dump(t, got), dump(t, want))
	}
}

// A host that slept from the last second of a day on wakes up in a day of its own.
func TestSIM31_HistoryAfterSleep(t *testing.T) {
	clk := &wall{at(t, "2026-12-17T16:59:59Z")}
	w := modeWorld(t, contracts.Realtime, clk)
	clk.t = at(t, "2026-12-18T01:00:00Z")
	w.Resync()
	if got, want := w.History(), newWorld(t, contracts.Weekday, "08:00:00").History(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after sleep\n got %s\nwant %s", dump(t, got), dump(t, want))
	}
}
