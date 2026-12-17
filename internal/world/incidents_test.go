package world

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

func facilityIn(fs []contracts.FacilityState, id string) (contracts.FacilityState, bool) {
	for _, f := range fs {
		if f.Id == id {
			return f, true
		}
	}
	return contracts.FacilityState{}, false
}

func deltaFacilities(d *contracts.Delta) []contracts.FacilityState {
	if d.Facilities == nil {
		return nil
	}
	return *d.Facilities
}

func deltaAlerts(d *contracts.Delta) []contracts.Alert {
	if d.Alerts == nil {
		return nil
	}
	return *d.Alerts
}

func deltaIncidents(d *contracts.Delta) []contracts.Incident {
	if d.Incidents == nil {
		return nil
	}
	return *d.Incidents
}

func TestSIM15_SnapshotRegistry(t *testing.T) {
	s := newWorld(t, contracts.Weekday, "07:00:00").Snapshot()
	want := map[string]int{"ESC": 6, "STR": 7, "LFT": 3, "PSD": 2, "GATE": 2}
	got := map[string]int{}
	for _, f := range s.Facilities {
		if f.Status != contracts.InService || f.IncidentId != nil {
			t.Errorf("%s: status %s incident %v", f.Id, f.Status, f.IncidentId)
		}
		got[strings.SplitN(f.Id, "-", 2)[0]]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("facility counts %v, want %v", got, want)
	}
}

const injectESCP2 = `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`

func TestSIM16_FacilityOutage(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:20:00")
	r := mustAck(t, w, injectESCP2)
	if r.Ack.IncidentId == nil || *r.Ack.IncidentId != "inc-0001" || r.Ack.Command != contracts.CommandNameInjectIncident {
		t.Fatalf("ack %+v", *r.Ack)
	}
	f, ok := facilityIn(deltaFacilities(r.Delta), "ESC-P2")
	if !ok || f.Status != contracts.OutOfService || f.IncidentId == nil || *f.IncidentId != "inc-0001" {
		t.Fatalf("delta facility %+v (found %v)", f, ok)
	}
	al := deltaAlerts(r.Delta)
	if len(al) != 1 || al[0].Key != contracts.AlertFacilityOutOfService || al[0].Params["facility_id"] != "ESC-P2" ||
		al[0].Severity != contracts.Warning || al[0].Subject != (contracts.AlertSubject{Kind: contracts.AlertSubjectKindFacility, Id: "ESC-P2"}) ||
		al[0].IncidentId == nil || *al[0].IncidentId != "inc-0001" || al[0].RaisedAt != "07:20:00" || al[0].ClearedAt != nil {
		t.Fatalf("alerts %+v", al)
	}
	in := deltaIncidents(r.Delta)
	if len(in) != 1 || in[0].Id != "inc-0001" || in[0].Type != contracts.IncidentTypeFacilityOutOfService ||
		in[0].FacilityId == nil || *in[0].FacilityId != "ESC-P2" || in[0].StartedAt != "07:20:00" || in[0].ClearedAt != nil {
		t.Fatalf("incidents %+v", in)
	}
	s := w.Snapshot()
	if f, _ := facilityIn(s.Facilities, "ESC-P2"); f.Status != contracts.OutOfService || len(s.Alerts) != 1 || len(s.Incidents) != 1 {
		t.Fatalf("snapshot facility %+v, %d alerts, %d incidents", f, len(s.Alerts), len(s.Incidents))
	}
	mustReject(t, w, injectESCP2, contracts.ReasonKeyIncidentAlreadyActive)
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-X9"}`, contracts.ReasonKeyUnknownFacility)
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P3"}`, contracts.ReasonKeyUnknownFacility)
	r = mustAck(t, w, `"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"LFT-1"}`)
	if *r.Ack.IncidentId != "inc-0002" {
		t.Fatalf("second incident id %s", *r.Ack.IncidentId)
	}
}

func delayCmd(minutes int, train string) string {
	if train == "" {
		return fmt.Sprintf(`"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":%d}`, minutes)
	}
	return fmt.Sprintf(`"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":%d,"train_id":%q}`, minutes, train)
}

func TestSIM17_TrainDelay(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	r := mustAck(t, w, delayCmd(3, ""))
	in := deltaIncidents(r.Delta)
	if len(in) != 1 || in[0].Type != contracts.IncidentTypeTrainDelay || in[0].TrainId == nil ||
		in[0].DelayMinutes == nil || *in[0].DelayMinutes != 3 || in[0].StartedAt != "07:00:00" {
		t.Fatalf("incidents %+v", in)
	}
	train := *in[0].TrainId
	al := deltaAlerts(r.Delta)
	if len(al) != 1 || al[0].Key != contracts.AlertTrainDelayed || al[0].Params["train_id"] != train ||
		al[0].Params["delay_minutes"] != "3" || al[0].Subject != (contracts.AlertSubject{Kind: contracts.AlertSubjectKindTrain, Id: train}) ||
		al[0].Severity != contracts.Warning || al[0].IncidentId == nil || *al[0].IncidentId != in[0].Id {
		t.Fatalf("alerts %+v", al)
	}
	mustReject(t, w, delayCmd(5, train), contracts.ReasonKeyIncidentAlreadyActive)

	var dep *contracts.Departure
	var depDelta contracts.Delta
	sawDelay := false
	for dep == nil && w.Now() < mustT(t, "07:30:00") {
		d := w.Step()
		if d.Trains != nil {
			for _, tr := range *d.Trains {
				if tr.Id == train && tr.DelayS == 180 {
					sawDelay = true
				}
			}
		}
		if d.Departures != nil {
			for _, x := range *d.Departures {
				if x.TrainId == train {
					dep, depDelta = &x, d
				}
			}
		}
	}
	if dep == nil || !sawDelay {
		t.Fatalf("departure %v, saw delay_s 180: %v", dep, sawDelay)
	}
	if dep.TrainId != train || mustT(t, dep.Actual)-mustT(t, dep.Scheduled) != 180 {
		t.Fatalf("next departure %+v, want %s delayed 180 s", *dep, train)
	}
	ci := deltaIncidents(&depDelta)
	ca := deltaAlerts(&depDelta)
	if len(ci) != 1 || ci[0].ClearedAt == nil || *ci[0].ClearedAt != dep.Actual {
		t.Fatalf("incident not cleared at departure: %+v", ci)
	}
	if len(ca) != 1 || ca[0].Key != contracts.AlertTrainDelayed || ca[0].ClearedAt == nil || *ca[0].ClearedAt != dep.Actual {
		t.Fatalf("alert not cleared at departure: %+v", ca)
	}
	if s := w.Snapshot(); len(s.Incidents) != 0 || len(s.Alerts) != 0 {
		t.Fatalf("snapshot still has %d incidents, %d alerts", len(s.Incidents), len(s.Alerts))
	}

	// A trainset not live now: the delay targets its earliest departure.
	live := map[contracts.TrainId]bool{}
	for _, tr := range w.Snapshot().Trains {
		live[tr.Id] = true
	}
	far := ""
	for i := w.lo; i < len(w.runs); i++ {
		if id := w.runs[i].dep.Trainset; !live[id] && i > w.hi+3 {
			far = id
			break
		}
	}
	idx := -1
	for i := w.lo; i < len(w.runs); i++ {
		if w.runs[i].dep.Trainset == far && !w.runs[i].departed {
			idx = i
			break
		}
	}
	mustAck(t, w, delayCmd(2, far))
	if w.runs[idx].delayS != 120 || w.expectedDeparture(&w.runs[idx]) != w.runs[idx].dep.Time+120 {
		t.Fatalf("far trainset %s run %d: delay %d", far, idx, w.runs[idx].delayS)
	}
	mustReject(t, w, delayCmd(2, "TS-99"), contracts.ReasonKeyUnknownTrain)

	late := newWorld(t, contracts.Weekday, "23:40:00")
	mustReject(t, late, delayCmd(3, ""), contracts.ReasonKeyNoUpcomingDeparture)
	mustReject(t, late, delayCmd(3, "TS-01"), contracts.ReasonKeyUnknownTrain)
}

func TestSIM18_Clear(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:20:00")
	mustAck(t, w, injectESCP2)
	runUntil(w, mustT(t, "07:25:00"))
	r := mustAck(t, w, `"command":"clear_incident","incident_id":"inc-0001"`)
	f, ok := facilityIn(deltaFacilities(r.Delta), "ESC-P2")
	if !ok || f.Status != contracts.InService || f.IncidentId != nil {
		t.Fatalf("facility %+v (found %v)", f, ok)
	}
	var cleared []contracts.Alert
	for _, a := range deltaAlerts(r.Delta) {
		if a.Key == contracts.AlertFacilityOutOfService {
			cleared = append(cleared, a)
		}
	}
	if len(cleared) != 1 || cleared[0].ClearedAt == nil || *cleared[0].ClearedAt != "07:25:00" {
		t.Fatalf("cleared alerts %+v", cleared)
	}
	in := deltaIncidents(r.Delta)
	if len(in) != 1 || in[0].Id != "inc-0001" || in[0].ClearedAt == nil || *in[0].ClearedAt != "07:25:00" {
		t.Fatalf("incidents %+v", in)
	}
	s := w.Snapshot()
	if len(s.Incidents) != 0 {
		t.Fatalf("snapshot incidents %+v", s.Incidents)
	}
	for _, a := range s.Alerts {
		if a.Key != contracts.AlertPlatformCrowded {
			t.Fatalf("snapshot still has alert %+v", a)
		}
	}
	mustReject(t, w, `"command":"clear_incident","incident_id":"inc-0001"`, contracts.ReasonKeyUnknownIncident)
	mustReject(t, w, `"command":"clear_incident","incident_id":"inc-0042"`, contracts.ReasonKeyUnknownIncident)

	// Clearing a train delay restores the scheduled departure.
	r = mustAck(t, w, delayCmd(10, ""))
	id := *r.Ack.IncidentId
	train := *deltaIncidents(r.Delta)[0].TrainId
	mustAck(t, w, fmt.Sprintf(`"command":"clear_incident","incident_id":%q`, id))
	for _, d := range runUntil(w, mustT(t, "07:45:00")) {
		if d.Departures == nil {
			continue
		}
		for _, dep := range *d.Departures {
			if dep.TrainId == train {
				if dep.Actual != dep.Scheduled {
					t.Fatalf("cleared delay still applied: %+v", dep)
				}
				return
			}
		}
	}
	t.Fatalf("train %s did not depart", train)
}

func TestSIM19_AlertsAreKeys(t *testing.T) {
	allowed := map[string]bool{"Id": true, "Key": true, "Severity": true, "RaisedAt": true, "ClearedAt": true, "IncidentId": true}
	rt := reflect.TypeFor[contracts.Alert]()
	for i := range rt.NumField() {
		f := rt.Field(i)
		k := f.Type.Kind()
		if k == reflect.Pointer {
			k = f.Type.Elem().Kind()
		}
		if k == reflect.String && !allowed[f.Name] {
			t.Errorf("contracts.Alert has free string field %s", f.Name)
		}
	}

	w := newWorld(t, contracts.Weekday, "05:00:00")
	var alerts []contracts.Alert
	collect := func(d contracts.Delta) {
		alerts = append(alerts, deltaAlerts(&d)...)
	}
	script := map[string][]string{
		"07:20:00": {injectESCP2, delayCmd(4, "")},
		"07:40:00": {`"command":"clear_incident","incident_id":"inc-0001"`},
		"17:30:00": {`"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"STR-P3"}`, delayCmd(60, "")},
	}
	for w.Now() < simtime.DayEnd {
		for _, body := range script[w.Now().String()] {
			collect(*mustAck(t, w, body).Delta)
		}
		collect(w.Step())
	}
	keys := map[contracts.AlertKey]int{}
	for _, a := range alerts {
		keys[a.Key]++
		if !a.Key.Valid() || !a.Severity.Valid() || !a.Subject.Kind.Valid() {
			t.Errorf("alert %+v outside enums", a)
		}
		for k, v := range a.Params {
			if len(v) > 32 || strings.ContainsAny(v, " \t\n") || strings.ContainsAny(k, " \t\n") {
				t.Errorf("alert %s param %s=%q is not a short token", a.Id, k, v)
			}
		}
	}
	for _, k := range []contracts.AlertKey{contracts.AlertFacilityOutOfService, contracts.AlertTrainDelayed, contracts.AlertPlatformCrowded} {
		if keys[k] == 0 {
			t.Errorf("no %s alert produced", k)
		}
	}
}

// TestLongDelayKeepsTracksFree is Review Focus 3: a delay longer than the same-track gap.
func TestLongDelayKeepsTracksFree(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:20:00")
	deltas := []contracts.Delta{*mustAck(t, w, delayCmd(60, "")).Delta}
	atPlatform := map[contracts.TrainState]bool{
		contracts.Arriving: true, contracts.DoorsOpen: true, contracts.Boarding: true,
		contracts.DoorsClosed: true, contracts.Departing: true,
	}
	lastSched := map[contracts.Track]contracts.SimTime{}
	end := mustT(t, "09:30:00")
	for w.Now() < end {
		d := w.Step()
		deltas = append(deltas, d)
		s := w.Snapshot()
		ids := map[contracts.TrainId]bool{}
		occupied := map[contracts.Track]contracts.TrainId{}
		for _, tr := range s.Trains {
			if ids[tr.Id] {
				t.Fatalf("%s: trainset %s live twice (SIM-10)", s.SimTime, tr.Id)
			}
			ids[tr.Id] = true
			if atPlatform[tr.State] {
				if o, ok := occupied[tr.Track]; ok {
					t.Fatalf("%s: track %d held by %s and %s", s.SimTime, tr.Track, o, tr.Id)
				}
				occupied[tr.Track] = tr.Id
			}
		}
		if d.Departures != nil {
			for _, dep := range *d.Departures {
				if dep.Scheduled < lastSched[dep.Track] {
					t.Fatalf("track %d departs %s after %s", dep.Track, dep.Scheduled, lastSched[dep.Track])
				}
				lastSched[dep.Track] = dep.Scheduled
			}
		}
	}
	complete := 0
	want := []contracts.TrainState{contracts.Approaching, contracts.Arriving, contracts.DoorsOpen, contracts.Boarding,
		contracts.DoorsClosed, contracts.Departing, contracts.Departed, stateRemoved}
	for k, s := range transitions(deltas) {
		if s[0].state != contracts.Approaching || s[len(s)-1].state != stateRemoved {
			continue
		}
		got := make([]contracts.TrainState, len(s))
		for i, x := range s {
			got[i] = x.state
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("train %v states %v", k, s)
		}
		complete++
	}
	if complete < 10 {
		t.Fatalf("only %d complete train lifecycles", complete)
	}
}

func platformAlighters(w *World) int {
	n := 0
	for k := range w.egress {
		for _, c := range w.egress[k] {
			n += c.n
		}
	}
	return n
}

func TestOutageSlowsEgress(t *testing.T) {
	// peak and area (alighter-seconds) of on-platform alighters over 07:25-07:35.
	measure := func(outage bool) (int, int) {
		w := newWorld(t, contracts.Weekday, "07:00:00")
		if outage {
			for _, id := range []string{"ESC-P1", "ESC-P2"} {
				mustAck(t, w, fmt.Sprintf(`"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":%q}`, id))
			}
		}
		runUntil(w, mustT(t, "07:25:00"))
		peak, area := 0, 0
		for w.Now() < mustT(t, "07:35:00") {
			w.Step()
			n := platformAlighters(w)
			peak, area = max(peak, n), area+n
		}
		return peak, area
	}
	basePeak, baseArea := measure(false)
	slowPeak, slowArea := measure(true)
	if slowPeak < basePeak || basePeak == 0 || slowArea <= baseArea {
		t.Fatalf("with outage peak %d area %d, without peak %d area %d", slowPeak, slowArea, basePeak, baseArea)
	}
	t.Logf("07:25-07:35 alighters on platform: peak %d / area %d without outage, peak %d / area %d with ESC-P1..P2 out",
		basePeak, baseArea, slowPeak, slowArea)
}

func TestJumpEndsIncidents(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:20:00")
	mustAck(t, w, injectESCP2)
	mustAck(t, w, delayCmd(5, ""))
	r := mustAck(t, w, `"command":"jump","time":"07:30:00"`)
	in := deltaIncidents(r.Delta)
	if len(in) != 2 || in[0].ClearedAt == nil || in[1].ClearedAt == nil {
		t.Fatalf("jump incidents %+v", in)
	}
	if f, _ := facilityIn(deltaFacilities(r.Delta), "ESC-P2"); f.Status != contracts.InService {
		t.Fatalf("ESC-P2 after jump %+v", f)
	}
	s := w.Snapshot()
	if len(s.Incidents) != 0 {
		t.Fatalf("incidents survive jump: %+v", s.Incidents)
	}
	mustReject(t, w, `"command":"clear_incident","incident_id":"inc-0001"`, contracts.ReasonKeyUnknownIncident)
	r = mustAck(t, w, injectESCP2)
	if *r.Ack.IncidentId != "inc-0003" {
		t.Fatalf("incident counter reset by jump: %s", *r.Ack.IncidentId)
	}
}

// TestSIM10_ChainedDelaysKeepTrainsetsUnique adds a 60-minute delay on the next undelayed
// departure every 5 minutes for an hour and asserts no trainset is ever live twice.
func TestSIM10_ChainedDelaysKeepTrainsetsUnique(t *testing.T) {
	for _, start := range []string{"07:00:00", "17:00:00"} {
		w := newWorld(t, contracts.Weekday, start)
		st := w.Now()
		acks := 0
		for w.Now() < st+3*3600 {
			if (w.Now()-st)%300 == 0 && w.Now() < st+3600 {
				for i := w.lo; i < len(w.runs); i++ {
					if r := w.Apply(cmd(t, delayCmd(60, w.runs[i].dep.Trainset))); r.Ack != nil {
						acks++
						break
					}
				}
			}
			w.Step()
			ids := map[contracts.TrainId]bool{}
			for _, tr := range w.Snapshot().Trains {
				if ids[tr.Id] {
					t.Fatalf("start %s: trainset %s live twice at %s", start, tr.Id, w.Now())
				}
				ids[tr.Id] = true
			}
		}
		if acks < 6 {
			t.Fatalf("start %s: only %d delays accepted", start, acks)
		}
	}
}
