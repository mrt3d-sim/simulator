package world

import (
	"math"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// totals counts passengers over the simulated day (SIM-12); internal, not in the contract.
type totals struct{ entries, alighted int }

// cohort is a group of alighted passengers on a platform until leaveAt.
type cohort struct {
	n       int
	leaveAt simtime.T
}

// dayRates holds per-second demand for one day type, indexed by t - DayStart.
// entry[i] is the entry rate of the second ending at DayStart+i; cumExit[i] is the
// summed exit rate over (DayStart, DayStart+i].
type dayRates struct {
	entry   []float64
	cumExit []float64
}

func newDayRates(a config.Assumptions, d contracts.DayType) *dayRates {
	n := int(simtime.DayEnd-simtime.DayStart) + 1
	r := &dayRates{entry: make([]float64, n), cumExit: make([]float64, n)}
	movements := float64(a.DailyMovements.Value[d])
	for i := 1; i < n; i++ {
		t := simtime.DayStart + simtime.T(i)
		base := movements * a.CurveWeight(d, t) / 900
		share := a.EntryShareAt(t)
		r.entry[i] = base * share
		r.cumExit[i] = r.cumExit[i-1] + base*(1-share)
	}
	return r
}

func (r *dayRates) index(t simtime.T) int {
	return int(min(max(t, simtime.DayStart), simtime.DayEnd) - simtime.DayStart)
}

// exitsBetween is the expected number of alighting passengers over (from, to].
func (r *dayRates) exitsBetween(from, to simtime.T) float64 {
	return r.cumExit[r.index(to)] - r.cumExit[r.index(from)]
}

func (w *World) dayRates() *dayRates {
	if w.rates == nil {
		w.rates = map[contracts.DayType]*dayRates{}
	}
	d := w.clock.DayType
	if w.rates[d] == nil {
		w.rates[d] = newDayRates(w.p.A, d)
	}
	return w.rates[d]
}

// poisson draws a Poisson(lambda) sample with Knuth's algorithm from the world rng.
func (w *World) poisson(lambda float64) int {
	if lambda <= 0 {
		return 0
	}
	limit := math.Exp(-lambda)
	k := 0
	for p := w.rng.Float64(); p > limit; p *= w.rng.Float64() {
		k++
	}
	return k
}

// stepDemand applies one second of passenger flow at t. Draw order is fixed: one entries
// draw, then one alight draw per run spawned at t in departure order.
func (w *World) stepDemand(t simtime.T, spawnedFrom int) {
	a := w.p.A
	rates := w.dayRates()

	if t > simtime.DayStart {
		n := w.poisson(rates.entry[rates.index(t)])
		if tr := w.entryTrack(t); tr > 0 && n > 0 {
			w.waiting[tr-1] += n
			w.totals.entries += n
		}
	}
	capacity := float64(a.TrainCapacity.Value)
	for i := spawnedFrom; i < w.hi; i++ {
		r := &w.runs[i]
		prev := simtime.DayStart
		if i > 0 {
			prev = w.runs[i-1].dep.Arrival
		}
		u := 0.85 + 0.3*w.rng.Float64()
		r.alight = int(math.Round(rates.exitsBetween(prev, r.dep.Arrival) * u))
		r.load = min(1, float64(r.alight)/capacity)
	}

	for k := range w.egress {
		kept := w.egress[k][:0]
		for _, c := range w.egress[k] {
			if c.leaveAt > t {
				kept = append(kept, c)
			}
		}
		w.egress[k] = kept
	}

	alightS := simtime.T(a.AlightS.Value)
	closeLead := simtime.T(a.DoorsCloseLeadS.Value)
	for i := w.lo; i < w.hi; i++ {
		r := &w.runs[i]
		if r.removed || !r.entered || t < r.doorsOpen {
			continue
		}
		k := r.dep.Track - 1
		switch {
		case t < r.doorsOpen+alightS:
			done := ceilDiv(r.alight*int(t-r.doorsOpen+1), a.AlightS.Value)
			if n := done - r.alighted; n > 0 {
				r.alighted = done
				w.totals.alighted += n
				w.egress[k] = append(w.egress[k], cohort{n: n, leaveAt: t + w.egressS()})
			}
			r.load = min(1, float64(r.alight-done)/capacity)
		case t < r.depart-closeLead && !r.departed:
			n := min(w.waiting[k], a.BoardRatePaxS.Value, a.TrainCapacity.Value-r.boarded)
			w.waiting[k] -= n
			r.boarded += n
			r.load = float64(r.boarded) / capacity
		}
	}
}

// entryTrack is the track of the first train whose doors have not closed yet, or 0 if none.
func (w *World) entryTrack(t simtime.T) int {
	lead := simtime.T(w.p.A.DoorsCloseLeadS.Value)
	for i := w.lo; i < len(w.runs); i++ {
		r := &w.runs[i]
		if r.removed || r.departed || (r.entered && t >= r.depart-lead) {
			continue
		}
		return r.dep.Track
	}
	return 0
}

// egressS is how long an alighting cohort stays on the platform, longer for each platform
// escalator or stair out of service.
func (w *World) egressS() simtime.T {
	a := w.p.A
	return simtime.T(math.Round(float64(a.EgressS.Value) * (1 + a.EgressPenaltyPerOutage.Value*float64(w.platformOutages()))))
}

func (w *World) platformOutages() int {
	n := 0
	for _, f := range w.cur.facilities {
		if f.Status != contracts.InService && isPlatformEgress(string(f.Id)) {
			n++
		}
	}
	return n
}

func isPlatformEgress(id string) bool {
	return len(id) > 5 && (id[:5] == "ESC-P" || id[:5] == "STR-P")
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
