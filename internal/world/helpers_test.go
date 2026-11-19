package world

import (
	"testing"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

const testSeed = 42

func testParams(t testing.TB, day contracts.DayType, start string) Params {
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
	st, err := simtime.Parse(start)
	if err != nil {
		t.Fatalf("parse start: %v", err)
	}
	return Params{Seed: testSeed, DayType: day, Start: st, Multiplier: 1, A: a, Timetables: tts, Facilities: fs}
}

func newWorld(t testing.TB, day contracts.DayType, start string) *World {
	t.Helper()
	w, err := New(testParams(t, day, start))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

// runUntil steps w until Now() reaches end and returns every delta.
func runUntil(w *World, end simtime.T) []contracts.Delta {
	var out []contracts.Delta
	for w.Now() < end {
		out = append(out, w.Step())
	}
	return out
}

type trainKey struct {
	id    contracts.TrainId
	sched contracts.SimTime
}

const stateRemoved contracts.TrainState = "removed"

type stateAt struct {
	state contracts.TrainState
	at    contracts.SimTime
	track contracts.Track
}

// transitions lists each train's state changes, keyed by trainset and scheduled departure,
// ending with stateRemoved when it appears in trains_removed.
func transitions(deltas []contracts.Delta) map[trainKey][]stateAt {
	out := map[trainKey][]stateAt{}
	live := map[contracts.TrainId]trainKey{}
	for _, d := range deltas {
		if d.Trains != nil {
			for _, tr := range *d.Trains {
				k := trainKey{tr.Id, tr.ScheduledDeparture}
				live[tr.Id] = k
				s := out[k]
				if len(s) == 0 || s[len(s)-1].state != tr.State {
					out[k] = append(s, stateAt{tr.State, d.SimTime, tr.Track})
				}
			}
		}
		if d.TrainsRemoved != nil {
			for _, id := range *d.TrainsRemoved {
				k := live[id]
				out[k] = append(out[k], stateAt{stateRemoved, d.SimTime, 0})
				delete(live, id)
			}
		}
	}
	return out
}

func mustT(t testing.TB, s string) simtime.T {
	t.Helper()
	v, err := simtime.Parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return v
}

// setWaiting overrides the waiting count of a track (test hook, SIM-14).
func (w *World) setWaiting(track, n int) { w.waiting[track-1] = n }

// boarded is the number of passengers boarded on departure index i.
func (w *World) boarded(i int) int { return w.runs[i].boarded }
