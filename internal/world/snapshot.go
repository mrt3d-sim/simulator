package world

import "github.com/mrt3d-sim/simulator/internal/contracts"

// Snapshot returns the full current state with seq = Seq(). Required arrays are never nil;
// EmittedAt is left zero for the engine to fill.
func (w *World) Snapshot() contracts.Snapshot {
	s := w.cur
	trains := make([]contracts.Train, len(s.trains))
	for i, lt := range s.trains {
		trains[i] = lt.t
	}
	return contracts.Snapshot{
		Type:             contracts.SnapshotTypeSnapshot,
		Seq:              w.seq,
		StationId:        StationID,
		SimTime:          s.time.String(),
		Clock:            w.clock,
		Trains:           trains,
		Platforms:        append([]contracts.Platform{}, s.platforms...),
		Facilities:       append([]contracts.FacilityState{}, s.facilities...),
		Alerts:           append([]contracts.Alert{}, s.alerts...),
		Incidents:        append([]contracts.Incident{}, s.incidents...),
		RecentDepartures: append([]contracts.Departure{}, s.recent...),
	}
}
