package world

import (
	"regexp"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

func TestSIM13_CrowdLevel(t *testing.T) {
	a := testParams(t, contracts.Weekday, "05:00:00").A
	tests := []struct {
		occ  float64
		want contracts.CrowdLevel
	}{
		{0, contracts.Normal},
		{0.59, contracts.Normal},
		{0.60, contracts.Busy},
		{0.85, contracts.Busy},
		{0.86, contracts.Crowded},
		{1, contracts.Crowded},
	}
	for _, tc := range tests {
		if got := CrowdLevel(tc.occ, a); got != tc.want {
			t.Errorf("CrowdLevel(%v) = %s, want %s", tc.occ, got, tc.want)
		}
	}
}

var alertIDRe = regexp.MustCompile(`^alr-\d{4}$`)

func crowdAlerts(d contracts.Delta) []contracts.Alert {
	var out []contracts.Alert
	if d.Alerts == nil {
		return nil
	}
	for _, a := range *d.Alerts {
		if a.Key == contracts.AlertPlatformCrowded {
			out = append(out, a)
		}
	}
	return out
}

func TestSIM14_CrowdAlertRaiseAndClear(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "23:59:58")

	w.setWaiting(1, 86)
	d := w.commandDelta()
	al := crowdAlerts(d)
	if len(al) != 1 {
		t.Fatalf("86 waiting: crowd alerts = %+v, want one raise", al)
	}
	raised := al[0]
	if !alertIDRe.MatchString(raised.Id) || raised.ClearedAt != nil || raised.Severity != contracts.Warning ||
		raised.Subject != (contracts.AlertSubject{Kind: contracts.AlertSubjectKindPlatform, Id: "1"}) ||
		len(raised.Params) != 1 || raised.Params["track"] != "1" || raised.RaisedAt != "23:59:58" {
		t.Fatalf("raised alert = %+v", raised)
	}
	if d.Platforms == nil || (*d.Platforms)[0].CrowdLevel != contracts.Crowded || (*d.Platforms)[0].Waiting != 86 {
		t.Fatalf("platforms = %+v", d.Platforms)
	}
	if s := w.Snapshot(); len(s.Alerts) != 1 || s.Alerts[0].Id != raised.Id {
		t.Fatalf("snapshot alerts = %+v", s.Alerts)
	}

	w.setWaiting(1, 85)
	if al := crowdAlerts(w.commandDelta()); len(al) != 0 {
		t.Fatalf("85 waiting cleared early: %+v", al)
	}
	if s := w.Snapshot(); len(s.Alerts) != 1 {
		t.Fatalf("snapshot alerts at 85 = %+v", s.Alerts)
	}

	w.setWaiting(1, 84)
	al = crowdAlerts(w.commandDelta())
	if len(al) != 1 || al[0].Id != raised.Id || al[0].ClearedAt == nil || *al[0].ClearedAt != "23:59:58" {
		t.Fatalf("84 waiting: crowd alerts = %+v, want clear of %s", al, raised.Id)
	}
	if s := w.Snapshot(); len(s.Alerts) != 0 {
		t.Fatalf("snapshot keeps cleared alert: %+v", s.Alerts)
	}

	w.setWaiting(1, 90)
	al = crowdAlerts(w.commandDelta())
	if len(al) != 1 || al[0].Id == raised.Id || al[0].ClearedAt != nil {
		t.Fatalf("second raise = %+v, want new id", al)
	}
}

type crowdRun struct {
	raises int
	busy   int
	at     []string
}

func observeCrowd(t *testing.T, start, end string) crowdRun {
	t.Helper()
	w := newWorld(t, contracts.Weekday, start)
	var cr crowdRun
	seen := map[string]bool{}
	for _, a := range w.Snapshot().Alerts {
		seen[a.Id] = true
	}
	for _, d := range runUntil(w, mustT(t, end)) {
		for _, a := range crowdAlerts(d) {
			if a.ClearedAt == nil && !seen[a.Id] {
				seen[a.Id] = true
				cr.raises++
				cr.at = append(cr.at, d.SimTime+" track "+a.Params["track"])
			}
		}
		if d.Platforms != nil {
			for _, p := range *d.Platforms {
				if p.CrowdLevel == contracts.Busy {
					cr.busy++
				}
			}
		}
	}
	return cr
}

func TestDemoScriptAMPeakGetsCrowded(t *testing.T) {
	am := observeCrowd(t, "07:15:00", "07:50:00")
	t.Logf("07:15-07:50 raises %d at %v, busy platform updates %d", am.raises, am.at, am.busy)
	if am.raises < 1 || am.busy < 1 {
		t.Fatalf("AM peak: raises %d busy %d, want at least one each", am.raises, am.busy)
	}
	noon := observeCrowd(t, "12:00:00", "13:00:00")
	if noon.raises != 0 {
		t.Fatalf("12:00-13:00 crowd raises at %v, want none", noon.at)
	}
}

func TestEgressPenaltyPerOutage(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	base := w.egressS()
	if base != simtime.T(w.p.A.EgressS.Value) {
		t.Fatalf("egress with no outage = %d, want %d", base, w.p.A.EgressS.Value)
	}
	fs := append([]contracts.FacilityState(nil), w.cur.facilities...)
	for i := range fs {
		switch fs[i].Id {
		case "ESC-P1", "STR-P2", "ESC-C1":
			fs[i].Status = contracts.OutOfService
		}
	}
	w.cur.facilities = fs
	want := simtime.T(float64(w.p.A.EgressS.Value) * (1 + 2*w.p.A.EgressPenaltyPerOutage.Value))
	if got := w.egressS(); got != want {
		t.Fatalf("egress with 2 platform outages = %d, want %d", got, want)
	}
}
