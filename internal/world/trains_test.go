package world

import (
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/timetable"
)

var days = []struct {
	day  contracts.DayType
	want int
}{
	{contracts.Weekday, 142},
	{contracts.WeekendHoliday, 109},
}

func fullDay(t *testing.T, day contracts.DayType) []contracts.Delta {
	t.Helper()
	return runUntil(newWorld(t, day, "05:00:00"), simtime.DayEnd)
}

// preStart counts the first runs whose doors open at or before 05:00:00: with the 420 s dwell
// (decision 110) they are already at the platform when the day starts, so no arrival is seen.
func preStart(t *testing.T, day contracts.DayType) int {
	p := testParams(t, day, "05:00:00")
	n := 0
	for _, d := range p.Timetables[day] {
		if d-simtime.T(p.A.DwellS.Value) <= simtime.DayStart {
			n++
		}
	}
	return n
}

func departures(deltas []contracts.Delta) []contracts.Departure {
	var out []contracts.Departure
	for _, d := range deltas {
		if d.Departures != nil {
			out = append(out, *d.Departures...)
		}
	}
	return out
}

func TestSIM06_FullDayDepartures(t *testing.T) {
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			p := testParams(t, tc.day, "05:00:00")
			deps := departures(fullDay(t, tc.day))
			csv := p.Timetables[tc.day]
			if len(deps) != tc.want || len(csv) != tc.want {
				t.Fatalf("departures = %d, csv = %d, want %d", len(deps), len(csv), tc.want)
			}
			for i, d := range deps {
				if d.Actual != csv[i].String() || d.Scheduled != d.Actual {
					t.Fatalf("departure %d = %+v, want %s", i, d, csv[i])
				}
			}
		})
	}
}

func TestSIM07_ArrivedOneDwellBeforeDeparted(t *testing.T) {
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			deltas := fullDay(t, tc.day)
			tr := transitions(deltas)
			deps := departures(deltas)
			if len(deps) != tc.want {
				t.Fatalf("departures = %d, want %d", len(deps), tc.want)
			}
			pre := preStart(t, tc.day)
			if pre != 1 {
				t.Fatalf("preStart = %d, want 1", pre)
			}
			for _, d := range deps[pre:] {
				var open *stateAt
				for _, s := range tr[trainKey{d.TrainId, d.Scheduled}] {
					if s.state == contracts.DoorsOpen {
						open = &s
						break
					}
				}
				if open == nil {
					t.Fatalf("%s %s: no doors_open", d.TrainId, d.Scheduled)
				}
				want := (mustT(t, d.Actual) - 420).String()
				if open.at != want || open.track != d.Track {
					t.Fatalf("%s %s: doors_open at %s track %d, want %s track %d", d.TrainId, d.Scheduled, open.at, open.track, want, d.Track)
				}
			}
		})
	}
}

func TestSIM08_StateOrder(t *testing.T) {
	order := []contracts.TrainState{contracts.Approaching, contracts.Arriving, contracts.DoorsOpen,
		contracts.Boarding, contracts.DoorsClosed, contracts.Departing, contracts.Departed, stateRemoved}
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			deltas := fullDay(t, tc.day)
			tr := transitions(deltas)
			if len(tr) != tc.want {
				t.Fatalf("trains = %d, want %d", len(tr), tc.want)
			}
			atStart := map[contracts.SimTime]bool{}
			for _, d := range departures(deltas)[:preStart(t, tc.day)] {
				atStart[d.Scheduled] = true
			}
			for k, ss := range tr {
				want := order
				if atStart[k.sched] {
					// at the platform at 05:00:00: the sequence starts after doors_open
					want = order[slices.Index(order, contracts.DoorsOpen)+1:]
				}
				if len(ss) != len(want) {
					t.Fatalf("%v: states %v", k, ss)
				}
				for i, s := range ss {
					if s.state != want[i] {
						t.Fatalf("%v: state %d = %s, want %s (%v)", k, i, s.state, want[i], ss)
					}
					if i > 0 && s.at < ss[i-1].at {
						t.Fatalf("%v: times decrease %v", k, ss)
					}
				}
			}
		})
	}
}

func occupiesTrack(s contracts.TrainState) bool { return s != contracts.Approaching }

func TestSIM09_NoTrackConflict(t *testing.T) {
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			deltas := fullDay(t, tc.day)
			live := map[contracts.TrainId]contracts.Train{}
			var arrivals []contracts.Track
			for _, d := range deltas {
				if d.TrainsRemoved != nil {
					for _, id := range *d.TrainsRemoved {
						delete(live, id)
					}
				}
				if d.Trains != nil {
					for _, tr := range *d.Trains {
						if old, ok := live[tr.Id]; tr.State == contracts.DoorsOpen && (!ok || old.State != contracts.DoorsOpen) {
							arrivals = append(arrivals, tr.Track)
						}
						live[tr.Id] = tr
					}
				}
				per := map[contracts.Track]int{}
				for _, tr := range live {
					if occupiesTrack(tr.State) {
						per[tr.Track]++
					}
				}
				for k, n := range per {
					if n > 1 {
						t.Fatalf("%s: %d trains on track %d", d.SimTime, n, k)
					}
				}
			}
			if want := tc.want - preStart(t, tc.day); len(arrivals) != want {
				t.Fatalf("arrivals = %d, want %d", len(arrivals), want)
			}
			for i := 1; i < len(arrivals); i++ {
				if arrivals[i] == arrivals[i-1] {
					t.Fatalf("arrivals %d and %d both on track %d", i-1, i, arrivals[i])
				}
			}
		})
	}
}

func TestSIM10_LiveTrainsetUnique(t *testing.T) {
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			w := newWorld(t, tc.day, "05:00:00")
			ids := map[contracts.TrainId]bool{}
			for w.Now() < simtime.DayEnd {
				w.Step()
				seen := map[contracts.TrainId]bool{}
				for _, tr := range w.Snapshot().Trains {
					if seen[tr.Id] {
						t.Fatalf("%s: %s live twice", w.Now(), tr.Id)
					}
					seen[tr.Id] = true
					ids[tr.Id] = true
				}
			}
			if len(ids) != 16 {
				t.Fatalf("trainsets seen = %d, want 16", len(ids))
			}
		})
	}
}

func TestSIM04_JumpRebuildsFromTimetable(t *testing.T) {
	p := testParams(t, contracts.Weekday, "07:00:00")
	w, err := New(p)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rng := rand.New(rand.NewPCG(uint64(p.Seed), 0x4d5254))
	sched := timetable.Build(p.Timetables[contracts.Weekday], p.A, rng)
	at := p.Start
	a := p.A
	type want struct {
		id    contracts.TrainId
		sched contracts.SimTime
		state contracts.TrainState
		track contracts.Track
	}
	var exp []want
	for _, d := range sched {
		appear := d.Arrival - simtime.T(a.ArrivingS.Value+a.ApproachLeadS.Value)
		gone := d.Time + simtime.T(a.DepartedAfterS.Value)
		if at < appear || at > gone {
			continue
		}
		var s contracts.TrainState
		switch {
		case at < d.Arrival-simtime.T(a.ArrivingS.Value):
			s = contracts.Approaching
		case at < d.Arrival:
			s = contracts.Arriving
		case at < d.Arrival+simtime.T(a.AlightS.Value):
			s = contracts.DoorsOpen
		case at < d.Time-simtime.T(a.DoorsCloseLeadS.Value):
			s = contracts.Boarding
		case at < d.Time:
			s = contracts.DoorsClosed
		case at < gone:
			s = contracts.Departing
		default:
			s = contracts.Departed
		}
		exp = append(exp, want{d.Trainset, d.Time.String(), s, d.Track})
	}
	if len(exp) == 0 {
		t.Fatal("no expected trains at 07:00:00; test is vacuous")
	}
	var got []want
	for _, tr := range w.Snapshot().Trains {
		got = append(got, want{tr.Id, tr.ScheduledDeparture, tr.State, tr.Track})
	}
	sort.Slice(got, func(i, j int) bool { return got[i].sched < got[j].sched })
	if len(got) != len(exp) {
		t.Fatalf("trains = %+v, want %+v", got, exp)
	}
	for i := range exp {
		if got[i] != exp[i] {
			t.Fatalf("train %d = %+v, want %+v", i, got[i], exp[i])
		}
	}
}

func TestTrainPositionsWithinGeometry(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	a := testParams(t, contracts.Weekday, "07:00:00").A
	for i := 0; i < 1800; i++ {
		w.Step()
		for _, tr := range w.Snapshot().Trains {
			p := float64(tr.PositionM)
			lo, hi := float64(a.StopPositionM.Value), float64(a.ApproachStartM.Value)
			switch tr.State {
			case contracts.DoorsOpen, contracts.Boarding, contracts.DoorsClosed:
				hi = lo
			case contracts.Departing, contracts.Departed:
				hi = float64(a.DepartedM.Value)
			case contracts.Arriving:
				hi = float64(a.ArrivingStartM.Value)
			case contracts.Approaching:
				lo = float64(a.ArrivingStartM.Value)
			}
			if p < lo || p > hi {
				t.Fatalf("%s %s %s position %v outside [%v,%v]", w.Now(), tr.Id, tr.State, p, lo, hi)
			}
		}
	}
}

func TestTrackGateHoldsFollowingTrain(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	a := w.p.A
	i := w.hi + 1
	const delay = 1800
	w.setDelay(i, delay)
	tr := w.runs[i].dep.Track
	next := i + 1
	for w.runs[next].dep.Track != tr {
		next++
	}
	held := false
	var deps []contracts.Departure
	for w.Now() < w.runs[i].dep.Time+delay+600 {
		d := w.Step()
		if d.Departures != nil {
			deps = append(deps, *d.Departures...)
		}
		occupied := map[contracts.Track]int{}
		for _, lt := range w.cur.trains {
			if occupiesTrack(lt.t.State) {
				occupied[lt.t.Track]++
			}
			if lt.idx == next && lt.t.State == contracts.Approaching && w.Now() > w.plannedEntry(&w.runs[next]) {
				held = true
				if lt.t.PositionM != float32(a.ArrivingStartM.Value) {
					t.Fatalf("held train at %v m, want %d", lt.t.PositionM, a.ArrivingStartM.Value)
				}
			}
		}
		for k, n := range occupied {
			if n > 1 {
				t.Fatalf("%s: %d trains on track %d", w.Now(), n, k)
			}
		}
	}
	if !held {
		t.Fatal("following train was never held at the gate")
	}
	r, f := w.runs[i], w.runs[next]
	if r.depart != r.dep.Time+delay {
		t.Fatalf("delayed departure %s, want %s", r.depart, r.dep.Time+delay)
	}
	if !f.held || f.entry != r.depart+simtime.T(a.DepartedAfterS.Value)+1 {
		t.Fatalf("follower entry %s, want %s", f.entry, r.depart+simtime.T(a.DepartedAfterS.Value)+1)
	}
	if want := max(f.dep.Time, f.doorsOpen+simtime.T(a.MinTurnbackS.Value)); f.depart != want {
		t.Fatalf("follower departure %s, want %s", f.depart, want)
	}
	last := map[contracts.Track]contracts.SimTime{}
	for _, d := range deps {
		if d.Scheduled < last[d.Track] {
			t.Fatalf("track %d departures out of order: %+v", d.Track, deps)
		}
		last[d.Track] = d.Scheduled
	}
}

// delayScenario steps until cond holds for run i, applies setDelay(i, delayS) as a command
// delta, then steps until run i is removed. It returns every delta.
func delayScenario(t *testing.T, w *World, i, delayS int, cond func(contracts.Train) bool) []contracts.Delta {
	t.Helper()
	var out []contracts.Delta
	applied := false
	for !w.runs[i].removed {
		if w.Now() >= simtime.DayEnd {
			t.Fatal("day ended before scenario finished")
		}
		out = append(out, w.Step())
		if applied {
			continue
		}
		for _, lt := range w.cur.trains {
			if lt.idx == i && cond(lt.t) {
				w.setDelay(i, delayS)
				out = append(out, w.commandDelta())
				applied = true
			}
		}
	}
	if !applied {
		t.Fatal("condition never held")
	}
	return out
}

func checkRunLifecycle(t *testing.T, deltas []contracts.Delta, r run) {
	t.Helper()
	order := []contracts.TrainState{contracts.Approaching, contracts.Arriving, contracts.DoorsOpen,
		contracts.Boarding, contracts.DoorsClosed, contracts.Departing, contracts.Departed, stateRemoved}
	ss := transitions(deltas)[trainKey{r.dep.Trainset, r.dep.Time.String()}]
	if len(ss) != len(order) {
		t.Fatalf("states %v", ss)
	}
	for k, s := range ss {
		if s.state != order[k] {
			t.Fatalf("state %d = %s, want %s (%v)", k, s.state, order[k], ss)
		}
	}
	for _, d := range deltas {
		if d.Departures == nil {
			continue
		}
		for _, dep := range *d.Departures {
			if dep.Actual != d.SimTime {
				t.Fatalf("departure %+v emitted at %s", dep, d.SimTime)
			}
		}
	}
}

func TestSetDelayLoweredMidBoarding(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	i := w.hi
	w.setDelay(i, 600)
	sched := w.runs[i].dep.Time
	deltas := delayScenario(t, w, i, 0, func(tr contracts.Train) bool {
		return tr.State == contracts.Boarding && w.Now() > sched+60
	})
	checkRunLifecycle(t, deltas, w.runs[i])
}

func TestSetDelayRaisedWhileDoorsClosed(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	i := w.hi
	deltas := delayScenario(t, w, i, 300, func(tr contracts.Train) bool {
		return tr.State == contracts.DoorsClosed
	})
	checkRunLifecycle(t, deltas, w.runs[i])
	if r := w.runs[i]; r.depart != r.dep.Time {
		t.Fatalf("departure moved to %s after doors closed, want %s", r.depart, r.dep.Time)
	}
}

func TestCommandDeltaCarriesLiveClock(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	w.clock.Multiplier = 10
	if w.Snapshot().Clock.Multiplier != 10 {
		t.Fatal("snapshot clock stale before re-render")
	}
	d := w.commandDelta()
	if d.Clock == nil || d.Clock.Multiplier != 10 || d.SimTime != "07:00:00" || d.Seq != 1 {
		t.Fatalf("command delta = %+v", d)
	}
}
