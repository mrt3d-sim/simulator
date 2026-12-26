package world

import (
	"math"
	"slices"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

const (
	day      = simtime.DayEnd + 1
	historyS = 110 * 60 // the longest past a chart shows: 120 minutes, the last ten ahead of now
	sampleS  = 15
	daySlots = int(day) / sampleS
)

// past is what the world remembers beside its runs so that History can look back (SIM-31).
type past struct {
	// pct is the occupancy of each track in whole percent, one per sampleS: yesterday's daySlots,
	// then today's. A closed station is empty, so slots never written are right as they are.
	pct   [tracks][]int
	eve   []run // yesterday's trains
	ended []ended
}

// ended is an incident as the delta at `at` cleared it.
type ended struct {
	in contracts.Incident
	at simtime.T
}

// livedDay reports whether the world stands at the end of a day it followed in real time.
func (w *World) livedDay() bool {
	return w.cur.time == simtime.DayEnd && w.cur.clock.Mode == modes[contracts.Realtime]
}

// dayBefore is what a world about to be rebuilt at target remembers of the day before: the one it
// lived, or that day simulated when target is so soon after midnight that a chart still shows it.
func (w *World) dayBefore(target simtime.T) past {
	eve := w
	if !w.livedDay() {
		eve = &World{p: w.p, clock: w.clock}
		if target < historyS {
			if w.Realtime() {
				_, eve.clock.DayType = wallTime(w.p.WallClock().AddDate(0, 0, -1))
			}
			eve.rebuild(simtime.DayEnd)
		}
	}
	p := past{eve: eve.runs}
	for k := range p.pct {
		p.pct[k] = make([]int, 2*daySlots)
		if eve.past.pct[k] != nil {
			copy(p.pct[k], eve.past.pct[k][daySlots:])
		}
	}
	for _, e := range eve.past.ended {
		if e.at >= day-historyS {
			p.ended = append(p.ended, ended{e.in, e.at - day})
		}
	}
	return p
}

func (w *World) sample(t simtime.T) {
	if t%sampleS != 0 {
		return
	}
	for k := range w.past.pct {
		w.past.pct[k][daySlots+int(t)/sampleS] = int(math.Round(w.occupancy(k) * 100))
	}
}

func (w *World) keepEnded(d contracts.Delta) {
	if d.Incidents == nil {
		return
	}
	for _, in := range *d.Incidents {
		if in.ClearedAt != nil {
			w.past.ended = append(w.past.ended, ended{in, w.cur.time})
		}
	}
}

// History is what a client would have counted in the last historyS seconds, had it followed the
// stream all that time.
func (w *World) History() contracts.History {
	now := w.cur.time
	first, last := int(now+day-historyS)/sampleS, int(now+day)/sampleS
	from := simtime.T(first*sampleS) - day
	h := contracts.History{
		From:      ((from + day) % day).String(),
		Platforms: []contracts.PlatformHistory{},
		Stops:     []contracts.Stop{},
		Incidents: []contracts.Incident{},
	}
	for k, pct := range w.past.pct {
		h.Platforms = append(h.Platforms, contracts.PlatformHistory{Track: k + 1, OccupancyPct: slices.Clone(pct[first : last+1])})
	}
	addStops := func(runs []run, ago simtime.T) {
		for _, r := range runs {
			if !r.entered || r.doorsOpen-ago > now || (r.departed && r.depart-ago < from) {
				continue
			}
			s := contracts.Stop{TrainId: r.dep.Trainset, Track: r.dep.Track, Scheduled: r.dep.Time.String(), Arrived: r.doorsOpen.String()}
			if r.departed {
				s.Actual = new(r.depart.String())
			}
			h.Stops = append(h.Stops, s)
		}
	}
	addStops(w.past.eve, day)
	addStops(w.runs, 0)
	for _, e := range w.past.ended {
		if e.at >= from {
			h.Incidents = append(h.Incidents, e.in)
		}
	}
	return h
}
