// Package world is the pure, deterministic simulation core of one terminus station.
package world

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/timetable"
)

// StationID is the Phase 1 station code.
const StationID = "BHI"

const (
	rngStream     = 0x4d5254
	recentMax     = 10
	minMultiplier = 1
	maxMultiplier = 60
)

// Params configures a world.
type Params struct {
	Seed       int64
	DayType    contracts.DayType
	Start      simtime.T
	Multiplier int
	A          config.Assumptions
	Timetables map[contracts.DayType][]simtime.T
	Facilities []seed.Facility

	// Mode is the initial clock mode; "" means simulated. Realtime takes the start, day type and
	// 1x from WallClock and ignores Start, DayType and Multiplier (decision 111).
	Mode contracts.ClockMode
	// WallClock is the host's current time. Nil when the run must not depend on it (recordings,
	// fast runs); return_to_realtime is then rejected.
	WallClock func() time.Time
}

// The modes a clock points to: shared, so clocks stay comparable with ==.
var modes = map[contracts.ClockMode]*contracts.ClockMode{
	contracts.Realtime:  new(contracts.Realtime),
	contracts.Simulated: new(contracts.Simulated),
	contracts.Recording: new(contracts.Recording),
}

// World owns the live simulated state. It is not safe for concurrent use.
type World struct {
	p     Params
	clock contracts.Clock
	seq   int64
	rng   *rand.Rand

	runs []run
	lo   int // first run not yet removed
	hi   int // first run not yet appeared

	cur state

	rates    map[contracts.DayType]*dayRates
	waiting  [tracks]int
	egress   [tracks][]cohort
	totals   totals
	alertSeq int // alert id counter for the process life; survives rebuild like seq
	incSeq   int // incident id counter for the process life; only accepted injects advance it

	delayRun map[string]int // active train_delay incident id -> run index

	past past
}

// state is the rendered, contract-level view at one simulated second. Slices are never
// mutated after rendering; a new state gets new slices where anything changed.
type state struct {
	time       simtime.T
	clock      contracts.Clock
	trains     []liveTrain
	platforms  []contracts.Platform
	facilities []contracts.FacilityState
	alerts     []contracts.Alert
	incidents  []contracts.Incident
	recent     []contracts.Departure
	departures []contracts.Departure // departures that happened on this tick
}

type liveTrain struct {
	idx int
	t   contracts.Train
}

// New validates p and returns a world at p.Start with seq 0.
func New(p Params) (*World, error) {
	if p.Mode == "" {
		p.Mode = contracts.Simulated
	}
	if !p.Mode.Valid() {
		return nil, fmt.Errorf("world: unknown clock mode %q", p.Mode)
	}
	if p.Mode == contracts.Realtime {
		if p.WallClock == nil {
			return nil, errors.New("world: realtime needs a wall clock")
		}
		p.Start, p.DayType = wallTime(p.WallClock())
		p.Multiplier = minMultiplier
	} else if !simtime.InJumpRange(p.Start) {
		return nil, fmt.Errorf("world: start %s outside %s-%s", p.Start, simtime.DayStart, simtime.DayEnd)
	}
	if p.Multiplier < minMultiplier || p.Multiplier > maxMultiplier {
		return nil, fmt.Errorf("world: multiplier %d outside %d-%d", p.Multiplier, minMultiplier, maxMultiplier)
	}
	if p.Seed < 0 {
		return nil, fmt.Errorf("world: seed %d is negative", p.Seed)
	}
	if !p.DayType.Valid() {
		return nil, fmt.Errorf("world: unknown day type %q", p.DayType)
	}
	if len(p.Timetables[p.DayType]) == 0 {
		return nil, fmt.Errorf("world: no timetable for %s", p.DayType)
	}
	w := &World{
		p:     p,
		clock: contracts.Clock{DayType: p.DayType, Multiplier: p.Multiplier, Seed: p.Seed, Mode: modes[p.Mode]},
	}
	w.rebuild(p.Start)
	return w, nil
}

// wallTime is the simulated time and day type of a wall-clock instant in WIB. Assumption: public
// holidays run the timetable of their weekday until a holiday list exists (decision 111).
func wallTime(now time.Time) (simtime.T, contracts.DayType) {
	t, d := simtime.FromWall(now)
	if d == time.Saturday || d == time.Sunday {
		return t, contracts.WeekendHoliday
	}
	return t, contracts.Weekday
}

// rebuild creates a fresh state for the current clock at DayStart and steps silently to target; a
// target before DayStart is the closed station at that time.
// seq is untouched.
func (w *World) rebuild(target simtime.T) {
	w.past = w.dayBefore(target)
	w.rng = rand.New(rand.NewPCG(uint64(w.clock.Seed), rngStream))
	sched := timetable.Build(w.p.Timetables[w.clock.DayType], w.p.A, w.rng)
	w.runs = make([]run, len(sched))
	for i, d := range sched {
		w.runs[i] = run{dep: d}
	}
	w.lo, w.hi = 0, 0
	w.waiting = [tracks]int{}
	w.egress = [tracks][]cohort{}
	w.totals = totals{}
	w.delayRun = map[string]int{}

	fs := make([]contracts.FacilityState, len(w.p.Facilities))
	for i, f := range w.p.Facilities {
		fs[i] = contracts.FacilityState{Id: f.ID, Status: contracts.InService}
	}
	w.cur = state{
		facilities: fs,
		alerts:     []contracts.Alert{},
		incidents:  []contracts.Incident{},
		recent:     []contracts.Departure{},
	}
	w.advance(min(target, simtime.DayStart))
	for w.cur.time < target {
		w.advance(w.cur.time + 1)
	}
}

// advance moves the simulation to t and renders the new current state. Before DayStart the station
// is closed: no trains, no passengers, no rng draws.
func (w *World) advance(t simtime.T) {
	var deps []contracts.Departure
	if t >= simtime.DayStart {
		spawnedFrom := w.hi
		deps = w.advanceTrains(t)
		w.stepDemand(t, spawnedFrom)
	}
	w.cur = w.render(t, deps)
	w.sample(t)
}

func (w *World) render(t simtime.T, deps []contracts.Departure) state {
	prev := w.cur
	platforms := w.renderPlatforms(t)
	alerts, incidents := w.endDepartedDelays(prev.alerts, prev.incidents)
	next := state{
		time:       t,
		clock:      w.clock,
		trains:     w.renderTrains(t),
		platforms:  platforms,
		facilities: prev.facilities,
		alerts:     w.crowdAlerts(alerts, platforms, t),
		incidents:  incidents,
		recent:     prev.recent,
		departures: deps,
	}
	if len(deps) > 0 {
		r := make([]contracts.Departure, 0, len(prev.recent)+len(deps))
		r = append(r, prev.recent...)
		r = append(r, deps...)
		if len(r) > recentMax {
			r = r[len(r)-recentMax:]
		}
		next.recent = r
	}
	return next
}

// Step advances one simulated second and returns the delta. At 23:59:59 it does not advance;
// it auto-pauses instead; in real time the caller must use Resync there. Callers must not call Step while the clock is paused; the only
// paused Step is the end-of-day one, which returns an otherwise empty delta.
func (w *World) Step() contracts.Delta {
	prev := w.cur
	if prev.time >= simtime.DayEnd {
		w.clock.Paused = true
		w.cur = w.render(prev.time, nil)
	} else {
		w.advance(prev.time + 1)
	}
	w.seq++
	d := diff(prev, w.cur, w.seq)
	w.keepEnded(d)
	return d
}

// commandDelta re-renders the current second after a command changed the world and returns
// its delta: next seq, same sim_time, always carrying clock.
func (w *World) commandDelta() contracts.Delta { return w.editDelta(nil) }

// editDelta applies edit to a copy of the current state (edit must replace, never mutate, the
// slices it changes), re-renders the current second and returns the command delta.
func (w *World) editDelta(edit func(*state)) contracts.Delta {
	prev := w.cur
	if edit != nil {
		edit(&w.cur)
	}
	w.cur = w.render(prev.time, nil)
	d := w.emitCommandDelta(prev)
	w.keepEnded(d)
	return d
}

// rebuildDelta rebuilds the world at target for the current clock and returns the delta from
// the state before; everything that ended (trains, alerts, incidents) is in it. Departures of the
// silent rebuild are not re-emitted: recent_departures is replaced only by a snapshot, which the
// engine publishes right after a rebuild.
func (w *World) rebuildDelta(target simtime.T) contracts.Delta {
	prev := w.cur
	w.rebuild(target)
	w.cur.departures = nil
	return w.emitCommandDelta(prev)
}

// Resync rebuilds the world at the current wall time and day type, at 1x and unpaused, and returns
// the delta. It is the real-time step over midnight and after a gap (host sleep, dropped backlog).
func (w *World) Resync() contracts.Delta {
	t, d := wallTime(w.p.WallClock())
	lived := w.livedDay()
	w.clock = contracts.Clock{DayType: d, Multiplier: minMultiplier, Seed: w.clock.Seed, Mode: modes[contracts.Realtime]}
	delta := w.rebuildDelta(t)
	if lived {
		w.keepEnded(delta)
	}
	return delta
}

// Realtime reports whether the clock follows the wall clock.
func (w *World) Realtime() bool { return *w.clock.Mode == contracts.Realtime }

// leaveRealtime turns a real-time clock into a simulated one; a recording stays a recording.
func (w *World) leaveRealtime() {
	if w.Realtime() {
		w.clock.Mode = modes[contracts.Simulated]
	}
}

func (w *World) emitCommandDelta(prev state) contracts.Delta {
	w.seq++
	d := diff(prev, w.cur, w.seq)
	c := w.clock
	d.Clock = &c
	return d
}

// Now is the current simulated time.
func (w *World) Now() simtime.T { return w.cur.time }

// Clock is the current clock settings.
func (w *World) Clock() contracts.Clock { return w.clock }

// Seq is the seq of the last emitted delta (0 before the first).
func (w *World) Seq() int64 { return w.seq }
