package world

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

const (
	minDelayMinutes = 1
	maxDelayMinutes = 60
)

func (w *World) newIncidentID() string {
	w.incSeq++
	return fmt.Sprintf("inc-%04d", w.incSeq)
}

// injectFacilityOutage puts a facility out of service (SIM-16).
func (w *World) injectFacilityOutage(spec contracts.FacilityOutageSpec) (string, contracts.Delta, contracts.ReasonKey) {
	i := slices.IndexFunc(w.cur.facilities, func(f contracts.FacilityState) bool { return f.Id == spec.FacilityId })
	if i < 0 {
		return "", contracts.Delta{}, contracts.ReasonKeyUnknownFacility
	}
	if w.cur.facilities[i].Status != contracts.InService {
		return "", contracts.Delta{}, contracts.ReasonKeyIncidentAlreadyActive
	}
	id := w.newIncidentID()
	now := w.cur.time.String()
	fid := spec.FacilityId
	d := w.editDelta(func(s *state) {
		fs := slices.Clone(s.facilities)
		fs[i] = contracts.FacilityState{Id: fid, Status: contracts.OutOfService, IncidentId: &id}
		s.facilities = fs
		s.incidents = append(slices.Clone(s.incidents), contracts.Incident{
			Id: id, Type: contracts.IncidentTypeFacilityOutOfService, FacilityId: &fid, StartedAt: now,
		})
		s.alerts = append(slices.Clone(s.alerts), contracts.Alert{
			Id:         w.newAlertID(),
			Key:        contracts.AlertFacilityOutOfService,
			Params:     map[string]string{"facility_id": fid},
			Severity:   contracts.Warning,
			Subject:    contracts.AlertSubject{Kind: contracts.AlertSubjectKindFacility, Id: fid},
			RaisedAt:   now,
			IncidentId: &id,
		})
	})
	return id, d, ""
}

// delayable reports whether run r can still take a delay: not departed and doors not closing.
func (w *World) delayable(r *run) bool {
	lead := simtime.T(w.p.A.DoorsCloseLeadS.Value)
	return !r.departed && !(r.entered && w.cur.time >= r.depart-lead)
}

// delayTarget is the earliest departure not yet at doors_closed, of trainset train if given;
// none while the station is closed before DayStart.
func (w *World) delayTarget(train *contracts.TrainId) (int, contracts.ReasonKey) {
	for i := w.lo; w.cur.time >= simtime.DayStart && i < len(w.runs); i++ {
		r := &w.runs[i]
		if r.removed || !w.delayable(r) || (train != nil && r.dep.Trainset != *train) {
			continue
		}
		return i, ""
	}
	if train != nil {
		return -1, contracts.ReasonKeyUnknownTrain
	}
	return -1, contracts.ReasonKeyNoUpcomingDeparture
}

// delayPassesDayEnd reports whether delaying departure idx leaves any departure after DayEnd
// (decision 112). It runs the trains to DayEnd on a copy, so active delays and trains held at the
// track gate count.
func (w *World) delayPassesDayEnd(idx, delayS int) bool {
	probe := World{p: w.p, runs: slices.Clone(w.runs), lo: w.lo, hi: w.hi, cur: state{time: w.cur.time}}
	probe.setDelay(idx, delayS)
	for t := w.cur.time + 1; t <= simtime.DayEnd; t++ {
		probe.advanceTrains(t)
	}
	return slices.ContainsFunc(probe.runs, func(r run) bool { return !r.departed })
}

// injectTrainDelay delays a departure (SIM-17); the incident ends when the train departs. A delay
// that would push any departure past DayEnd is rejected, never capped.
func (w *World) injectTrainDelay(spec contracts.TrainDelaySpec) (string, contracts.Delta, contracts.ReasonKey) {
	if spec.DelayMinutes < minDelayMinutes || spec.DelayMinutes > maxDelayMinutes {
		return "", contracts.Delta{}, contracts.ReasonKeyInvalidRequest
	}
	idx, reason := w.delayTarget(spec.TrainId)
	if reason != "" {
		return "", contracts.Delta{}, reason
	}
	for _, j := range w.delayRun {
		if j == idx {
			return "", contracts.Delta{}, contracts.ReasonKeyIncidentAlreadyActive
		}
	}
	if w.delayPassesDayEnd(idx, spec.DelayMinutes*60) {
		return "", contracts.Delta{}, contracts.ReasonKeyDelayPastServiceEnd
	}
	id := w.newIncidentID()
	w.delayRun[id] = idx
	w.setDelay(idx, spec.DelayMinutes*60)
	now := w.cur.time.String()
	train := w.runs[idx].dep.Trainset
	mins := spec.DelayMinutes
	d := w.editDelta(func(s *state) {
		s.incidents = append(slices.Clone(s.incidents), contracts.Incident{
			Id: id, Type: contracts.IncidentTypeTrainDelay, TrainId: &train, DelayMinutes: &mins, StartedAt: now,
		})
		s.alerts = append(slices.Clone(s.alerts), contracts.Alert{
			Id:         w.newAlertID(),
			Key:        contracts.AlertTrainDelayed,
			Params:     map[string]string{"train_id": train, "delay_minutes": strconv.Itoa(mins)},
			Severity:   contracts.Warning,
			Subject:    contracts.AlertSubject{Kind: contracts.AlertSubjectKindTrain, Id: train},
			RaisedAt:   now,
			IncidentId: &id,
		})
	})
	return id, d, ""
}

// clearIncident ends an active incident and its alert (SIM-18).
func (w *World) clearIncident(id string) (contracts.Delta, contracts.ReasonKey) {
	i := slices.IndexFunc(w.cur.incidents, func(in contracts.Incident) bool { return in.Id == id })
	if i < 0 {
		return contracts.Delta{}, contracts.ReasonKeyUnknownIncident
	}
	if idx, ok := w.delayRun[id]; ok {
		delete(w.delayRun, id)
		w.setDelay(idx, 0)
	}
	d := w.editDelta(func(s *state) {
		s.incidents, s.alerts = withoutIncident(s.incidents, s.alerts, id)
		fi := slices.IndexFunc(s.facilities, func(f contracts.FacilityState) bool {
			return f.IncidentId != nil && *f.IncidentId == id
		})
		if fi >= 0 {
			fs := slices.Clone(s.facilities)
			fs[fi] = contracts.FacilityState{Id: fs[fi].Id, Status: contracts.InService}
			s.facilities = fs
		}
	})
	return d, ""
}

// endDepartedDelays removes train_delay incidents (and their alerts) whose train has entered
// departing; diff then emits them with cleared_at. Unchanged slices are returned as is.
func (w *World) endDepartedDelays(alerts []contracts.Alert, incidents []contracts.Incident) ([]contracts.Alert, []contracts.Incident) {
	for _, in := range incidents {
		idx, ok := w.delayRun[in.Id]
		if !ok || !w.runs[idx].departed {
			continue
		}
		delete(w.delayRun, in.Id)
		incidents, alerts = withoutIncident(incidents, alerts, in.Id)
	}
	return alerts, incidents
}

// withoutIncident returns new slices without incident id and the alerts it raised.
func withoutIncident(incidents []contracts.Incident, alerts []contracts.Alert, id string) ([]contracts.Incident, []contracts.Alert) {
	ins := slices.DeleteFunc(slices.Clone(incidents), func(in contracts.Incident) bool { return in.Id == id })
	als := slices.DeleteFunc(slices.Clone(alerts), func(a contracts.Alert) bool {
		return a.IncidentId != nil && *a.IncidentId == id
	})
	return ins, als
}
