package world

import (
	"maps"

	"github.com/mrt3d-sim/simulator/internal/contracts"
)

// diff builds the delta from prev to next. Changed items are upserted whole; vanished trains
// go to trains_removed; ended alerts and incidents are emitted once with cleared_at.
// Empty optional arrays are omitted; clock is included only when it changed.
func diff(prev, next state, seq int64) contracts.Delta {
	d := contracts.Delta{
		Type:      contracts.DeltaTypeDelta,
		Seq:       seq,
		StationId: StationID,
		SimTime:   next.time.String(),
	}
	if next.clock != prev.clock {
		c := next.clock
		d.Clock = &c
	}
	up, removed := diffTrains(prev.trains, next.trains)
	d.Trains = nonEmpty(up)
	d.TrainsRemoved = nonEmpty(removed)
	d.Platforms = nonEmpty(diffPlatforms(prev.platforms, next.platforms))
	d.Facilities = nonEmpty(diffFacilities(prev.facilities, next.facilities))
	d.Alerts = nonEmpty(diffAlerts(prev.alerts, next.alerts, next.time.String()))
	d.Incidents = nonEmpty(diffIncidents(prev.incidents, next.incidents, next.time.String()))
	d.Departures = nonEmpty(next.departures)
	return d
}

func nonEmpty[T any](s []T) *[]T {
	if len(s) == 0 {
		return nil
	}
	c := append([]T(nil), s...)
	return &c
}

// diffTrains matches trains by id (the contract upsert key), so a rebuild that puts a different
// train at the same departure index still removes the old trainset.
func diffTrains(prev, next []liveTrain) (up []contracts.Train, removed []contracts.TrainId) {
	old := make(map[contracts.TrainId]contracts.Train, len(prev))
	for _, lt := range prev {
		old[lt.t.Id] = lt.t
	}
	cur := make(map[contracts.TrainId]bool, len(next))
	for _, lt := range next {
		cur[lt.t.Id] = true
		if o, ok := old[lt.t.Id]; !ok || o != lt.t {
			up = append(up, lt.t)
		}
	}
	for _, lt := range prev {
		if !cur[lt.t.Id] {
			removed = append(removed, lt.t.Id)
		}
	}
	return up, removed
}

func diffPlatforms(prev, next []contracts.Platform) []contracts.Platform {
	old := map[contracts.Track]contracts.Platform{}
	for _, p := range prev {
		old[p.Track] = p
	}
	var out []contracts.Platform
	for _, p := range next {
		if o, ok := old[p.Track]; !ok || !platformEqual(o, p) {
			out = append(out, p)
		}
	}
	return out
}

func platformEqual(a, b contracts.Platform) bool {
	return a.Track == b.Track && a.Waiting == b.Waiting && a.Occupancy == b.Occupancy &&
		a.CrowdLevel == b.CrowdLevel && ptrEqual(a.NextDeparture, b.NextDeparture)
}

func diffFacilities(prev, next []contracts.FacilityState) []contracts.FacilityState {
	old := map[contracts.FacilityId]contracts.FacilityState{}
	for _, f := range prev {
		old[f.Id] = f
	}
	var out []contracts.FacilityState
	for _, f := range next {
		o, ok := old[f.Id]
		if !ok || o.Status != f.Status || !ptrEqual(o.IncidentId, f.IncidentId) {
			out = append(out, f)
		}
	}
	return out
}

func diffAlerts(prev, next []contracts.Alert, now contracts.SimTime) []contracts.Alert {
	old := map[string]contracts.Alert{}
	for _, a := range prev {
		old[a.Id] = a
	}
	cur := map[string]bool{}
	var out []contracts.Alert
	for _, a := range next {
		cur[a.Id] = true
		if o, ok := old[a.Id]; !ok || !alertEqual(o, a) {
			out = append(out, a)
		}
	}
	for _, a := range prev {
		if !cur[a.Id] && a.ClearedAt == nil {
			c := now
			a.ClearedAt = &c
			out = append(out, a)
		}
	}
	return out
}

func alertEqual(a, b contracts.Alert) bool {
	return a.Id == b.Id && a.Key == b.Key && a.Severity == b.Severity && a.Subject == b.Subject &&
		a.RaisedAt == b.RaisedAt && ptrEqual(a.ClearedAt, b.ClearedAt) &&
		ptrEqual(a.IncidentId, b.IncidentId) && maps.Equal(a.Params, b.Params)
}

func diffIncidents(prev, next []contracts.Incident, now contracts.SimTime) []contracts.Incident {
	old := map[string]contracts.Incident{}
	for _, in := range prev {
		old[in.Id] = in
	}
	cur := map[string]bool{}
	var out []contracts.Incident
	for _, in := range next {
		cur[in.Id] = true
		if o, ok := old[in.Id]; !ok || !incidentEqual(o, in) {
			out = append(out, in)
		}
	}
	for _, in := range prev {
		if !cur[in.Id] && in.ClearedAt == nil {
			c := now
			in.ClearedAt = &c
			out = append(out, in)
		}
	}
	return out
}

func incidentEqual(a, b contracts.Incident) bool {
	return a.Id == b.Id && a.Type == b.Type && a.StartedAt == b.StartedAt &&
		ptrEqual(a.ClearedAt, b.ClearedAt) && ptrEqual(a.DelayMinutes, b.DelayMinutes) &&
		ptrEqual(a.FacilityId, b.FacilityId) && ptrEqual(a.TrainId, b.TrainId)
}

func ptrEqual[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
