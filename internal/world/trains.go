package world

import (
	"math"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/timetable"
)

const tracks = 2

// run is the lifecycle of the train serving one scheduled departure, keyed by dep.Index.
type run struct {
	dep    timetable.Departure
	delayS int // incident delay on the departure (Task 6 sets it through setDelay)

	appeared bool
	held     bool // waited at the track gate after its planned arriving time
	entered  bool // entered arriving; entry, doorsOpen and depart are fixed
	departed bool // entered departing; its Departure record was emitted
	removed  bool

	entry     simtime.T
	doorsOpen simtime.T
	depart    simtime.T // expected departure D; fixed once departed

	alight   int // passengers on board at arrival, drawn when the run spawns
	alighted int
	boarded  int
	load     float64
}

func (w *World) appearAt(r *run) simtime.T {
	a := w.p.A
	return r.dep.Arrival - simtime.T(a.ArrivingS.Value+a.ApproachLeadS.Value)
}

func (w *World) plannedEntry(r *run) simtime.T {
	return r.dep.Arrival - simtime.T(w.p.A.ArrivingS.Value)
}

// expectedDeparture is D = max(scheduled + delay, doorsOpen + MinTurnbackS) once entered,
// scheduled + delay before.
func (w *World) expectedDeparture(r *run) simtime.T {
	if r.departed {
		return r.depart
	}
	d := r.dep.Time + simtime.T(r.delayS)
	if r.entered {
		d = max(d, r.doorsOpen+simtime.T(w.p.A.MinTurnbackS.Value))
	}
	return d
}

// setDelay sets the incident delay on departure idx at the current time. Once the doors are
// closing (doors_closed or later) the departure is frozen; otherwise D never falls before
// now + DoorsCloseLeadS + 1, so the train still passes doors_closed and departs on a later tick.
func (w *World) setDelay(idx, delayS int) {
	r := &w.runs[idx]
	now := w.cur.time
	lead := simtime.T(w.p.A.DoorsCloseLeadS.Value)
	if r.departed || (r.entered && now >= r.depart-lead) {
		return
	}
	r.delayS = delayS
	r.depart = w.expectedDeparture(r)
	if r.entered {
		r.depart = max(r.depart, now+lead+1)
	}
}

// trackFree reports whether every earlier run on run i's track has been removed, so run i may
// enter arriving (SIM-09 gate; also keeps departures per track in order).
func (w *World) trackFree(i int) bool {
	tr := w.runs[i].dep.Track
	for j := w.lo; j < i; j++ {
		if w.runs[j].dep.Track == tr && !w.runs[j].removed {
			return false
		}
	}
	return true
}

// advanceTrains moves every live run to t in departure order and returns the departures that
// happened at t.
func (w *World) advanceTrains(t simtime.T) []contracts.Departure {
	a := w.p.A
	for w.hi < len(w.runs) && w.appearAt(&w.runs[w.hi]) <= t {
		w.runs[w.hi].appeared = true
		w.hi++
	}
	var deps []contracts.Departure
	for i := w.lo; i < w.hi; i++ {
		r := &w.runs[i]
		if r.removed {
			continue
		}
		if !r.entered {
			pe := w.plannedEntry(r)
			if t < pe {
				continue
			}
			if !w.trackFree(i) {
				r.held = true
				continue
			}
			r.entered = true
			r.entry = pe
			if r.held {
				r.entry = t
			}
			r.doorsOpen = r.entry + simtime.T(a.ArrivingS.Value)
			r.depart = w.expectedDeparture(r)
		}
		if !r.departed && t >= r.depart {
			r.departed = true
			deps = append(deps, contracts.Departure{
				TrainId:   r.dep.Trainset,
				Track:     r.dep.Track,
				Scheduled: r.dep.Time.String(),
				Actual:    r.depart.String(),
			})
		}
		if t > r.depart+simtime.T(a.DepartedAfterS.Value) {
			r.removed = true
		}
	}
	for w.lo < w.hi && w.runs[w.lo].removed {
		w.lo++
	}
	return deps
}

// trainAt renders run r at t.
func (w *World) trainAt(r *run, t simtime.T) contracts.Train {
	a := w.p.A
	stop := float64(a.StopPositionM.Value)
	var st contracts.TrainState
	var pos float64
	switch {
	case !r.entered:
		st = contracts.Approaching
		pos = lerp(float64(a.ApproachStartM.Value), float64(a.ArrivingStartM.Value), t-w.appearAt(r), a.ApproachLeadS.Value)
	case t < r.doorsOpen:
		st = contracts.Arriving
		pos = lerp(float64(a.ArrivingStartM.Value), stop, t-r.entry, a.ArrivingS.Value)
	case t < r.doorsOpen+simtime.T(a.AlightS.Value):
		st, pos = contracts.DoorsOpen, stop
	case t < r.depart-simtime.T(a.DoorsCloseLeadS.Value):
		st, pos = contracts.Boarding, stop
	case t < r.depart:
		st, pos = contracts.DoorsClosed, stop
	case t < r.depart+simtime.T(a.DepartedAfterS.Value):
		st = contracts.Departing
		pos = lerp(stop, float64(a.DepartedM.Value), t-r.depart, a.DepartedAfterS.Value)
	default:
		st, pos = contracts.Departed, float64(a.DepartedM.Value)
	}
	return contracts.Train{
		Id:                 r.dep.Trainset,
		State:              st,
		Track:              r.dep.Track,
		Load:               round2(r.load),
		DelayS:             int(w.expectedDeparture(r) - r.dep.Time),
		PositionM:          float32(math.Round(pos*10) / 10),
		ScheduledDeparture: r.dep.Time.String(),
	}
}

func (w *World) renderTrains(t simtime.T) []liveTrain {
	out := make([]liveTrain, 0, w.hi-w.lo)
	for i := w.lo; i < w.hi; i++ {
		r := &w.runs[i]
		if r.removed {
			continue
		}
		out = append(out, liveTrain{idx: i, t: w.trainAt(r, t)})
	}
	return out
}

// nextDepartures returns, per track, the expected departure of the first train not yet
// departing, or -1 if none.
func (w *World) nextDepartures() [tracks]simtime.T {
	out := [tracks]simtime.T{-1, -1}
	found := 0
	for i := w.lo; i < len(w.runs) && found < tracks; i++ {
		r := &w.runs[i]
		k := r.dep.Track - 1
		if r.departed || out[k] >= 0 {
			continue
		}
		out[k] = w.expectedDeparture(r)
		found++
	}
	return out
}

func lerp(from, to float64, elapsed simtime.T, span int) float64 {
	f := float64(elapsed) / float64(span)
	f = min(max(f, 0), 1)
	return from + (to-from)*f
}

func round2(x float64) float32 { return float32(math.Round(x*100) / 100) }
