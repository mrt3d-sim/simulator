package world

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

func TestNewRejectsInvalidParams(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*Params)
	}{
		{"start before 05:00:00", func(p *Params) { p.Start = simtime.DayStart - 1 }},
		{"start after 23:59:59", func(p *Params) { p.Start = simtime.DayEnd + 1 }},
		{"multiplier 0", func(p *Params) { p.Multiplier = 0 }},
		{"multiplier 61", func(p *Params) { p.Multiplier = 61 }},
		{"negative seed", func(p *Params) { p.Seed = -1 }},
		{"unknown day type", func(p *Params) { p.DayType = "holiday" }},
		{"missing timetable", func(p *Params) { delete(p.Timetables, contracts.Weekday) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(t, contracts.Weekday, "07:00:00")
			tc.mod(&p)
			if _, err := New(p); err == nil {
				t.Fatal("New accepted invalid params")
			}
		})
	}
}

func TestNewStartsAtSeqZero(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	if w.Seq() != 0 || w.Snapshot().Seq != 0 {
		t.Fatalf("seq = %d, snapshot seq = %d, want 0", w.Seq(), w.Snapshot().Seq)
	}
	if got := w.Now().String(); got != "07:00:00" {
		t.Fatalf("Now = %s", got)
	}
	c := w.Clock()
	if c.Seed != testSeed || c.DayType != contracts.Weekday || c.Multiplier != 1 || c.Paused {
		t.Fatalf("clock = %+v", c)
	}
}

func TestSIM01_TicksAdvanceClock(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	prev := w.Now()
	for i := 1; i <= 3600; i++ {
		d := w.Step()
		if d.Seq != int64(i) {
			t.Fatalf("step %d: seq = %d", i, d.Seq)
		}
		st := mustT(t, d.SimTime)
		if st != prev+1 {
			t.Fatalf("step %d: sim_time %s, want %s", i, d.SimTime, prev+1)
		}
		if d.Type != contracts.DeltaTypeDelta || d.StationId != StationID {
			t.Fatalf("step %d: type %q station %q", i, d.Type, d.StationId)
		}
		prev = st
	}
	if got := w.Now().String(); got != "08:00:00" {
		t.Fatalf("Now = %s, want 08:00:00", got)
	}
	if w.Seq() != 3600 || w.Snapshot().Seq != 3600 {
		t.Fatalf("seq = %d", w.Seq())
	}
}

// Review Focus 1. The first weekday train appears at 04:59:50 (05:06:30 minus dwell, arriving and
// approach lead), so 05:00:00 carries one train; "trains":[] is checked after the last train.
func TestSnapshotEmptyArraysNotNull(t *testing.T) {
	tests := []struct {
		start string
		want  []string
	}{
		{"05:00:00", []string{`"alerts":[]`, `"incidents":[]`, `"recent_departures":[]`}},
		{"23:59:58", []string{`"trains":[]`, `"alerts":[]`, `"incidents":[]`}},
	}
	for _, tc := range tests {
		js := marshalSnapshot(t, newWorld(t, contracts.Weekday, tc.start))
		for _, want := range tc.want {
			if !strings.Contains(js, want) {
				t.Errorf("%s: snapshot missing %s: %s", tc.start, want, js)
			}
		}
		if strings.Contains(js, "null") {
			t.Errorf("%s: snapshot contains null: %s", tc.start, js)
		}
	}
	w := newWorld(t, contracts.Weekday, "05:00:00")
	s := w.Snapshot()
	if s.Type != contracts.SnapshotTypeSnapshot || s.StationId != StationID || s.SimTime != "05:00:00" {
		t.Errorf("header = %q %q %q", s.Type, s.StationId, s.SimTime)
	}
	if len(s.Platforms) != 2 || s.Platforms[0].Track != 1 || s.Platforms[1].Track != 2 {
		t.Fatalf("platforms = %+v", s.Platforms)
	}
	for _, p := range s.Platforms {
		if p.Waiting != 0 || p.Occupancy != 0 || p.CrowdLevel != contracts.Normal || p.NextDeparture == nil {
			t.Errorf("platform = %+v", p)
		}
	}
	if *s.Platforms[0].NextDeparture != "05:06:30" {
		t.Errorf("track 1 next_departure = %s, want 05:06:30", *s.Platforms[0].NextDeparture)
	}
	p := testParams(t, contracts.Weekday, "05:00:00")
	if len(s.Facilities) != len(p.Facilities) {
		t.Fatalf("facilities = %d, want %d", len(s.Facilities), len(p.Facilities))
	}
	for i, f := range s.Facilities {
		if f.Id != p.Facilities[i].ID || f.Status != contracts.InService || f.IncidentId != nil {
			t.Errorf("facility %d = %+v", i, f)
		}
	}
}

func marshalSnapshot(t *testing.T, w *World) string {
	t.Helper()
	b, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func TestSnapshotAfterLastTrainOmitsNextDeparture(t *testing.T) {
	s := newWorld(t, contracts.Weekday, "23:59:58").Snapshot()
	if len(s.Trains) != 0 || len(s.Platforms) != 2 {
		t.Fatalf("trains %d platforms %d", len(s.Trains), len(s.Platforms))
	}
	for _, p := range s.Platforms {
		if p.NextDeparture != nil {
			t.Fatalf("track %d next_departure = %s after last train", p.Track, *p.NextDeparture)
		}
	}
}

func TestSnapshotRecentDeparturesLastTen(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "12:00:00")
	s := w.Snapshot()
	if len(s.RecentDepartures) != 10 {
		t.Fatalf("recent = %d, want 10", len(s.RecentDepartures))
	}
	for i := 1; i < len(s.RecentDepartures); i++ {
		if s.RecentDepartures[i].Actual <= s.RecentDepartures[i-1].Actual {
			t.Fatalf("recent not newest last: %+v", s.RecentDepartures)
		}
	}
	if last := s.RecentDepartures[9].Actual; last > "12:00:00" {
		t.Fatalf("recent includes future departure %s", last)
	}
}

func TestDiffReplacesWholeItem(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	prev := map[contracts.TrainId]contracts.TrainState{}
	for _, tr := range w.Snapshot().Trains {
		prev[tr.Id] = tr.State
	}
	for i := 0; i < 3600; i++ {
		d := w.Step()
		if d.Trains == nil {
			continue
		}
		for _, tr := range *d.Trains {
			old, ok := prev[tr.Id]
			prev[tr.Id] = tr.State
			if !ok || old == tr.State {
				continue
			}
			var inSnap *contracts.Train
			for _, s := range w.Snapshot().Trains {
				if s.Id == tr.Id {
					inSnap = &s
				}
			}
			if inSnap == nil || *inSnap != tr {
				t.Fatalf("delta item %+v != snapshot item %+v", tr, inSnap)
			}
			if tr.ScheduledDeparture == "" || tr.Track < 1 || tr.Track > 2 || tr.PositionM <= 0 {
				t.Fatalf("incomplete item %+v", tr)
			}
			return
		}
	}
	t.Fatal("no state change seen")
}

func TestDeltaOmitsEmptyArrays(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "23:50:00")
	b, err := json.Marshal(w.Step())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, k := range []string{"trains", "trains_removed", "platforms", "facilities", "alerts", "incidents", "departures", "clock"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Fatalf("idle delta carries %s: %s", k, b)
		}
	}
	if strings.Contains(string(b), "null") {
		t.Fatalf("idle delta contains null: %s", b)
	}
}

func TestEndOfDayAutoPause(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "23:59:58")
	d1 := w.Step()
	if d1.SimTime != "23:59:59" || d1.Clock != nil {
		t.Fatalf("first step: sim_time %s clock %+v", d1.SimTime, d1.Clock)
	}
	d2 := w.Step()
	if w.Now().String() != "23:59:59" {
		t.Fatalf("Now = %s", w.Now())
	}
	if d2.SimTime != "23:59:59" || d2.Clock == nil || !d2.Clock.Paused || d2.Seq != 2 {
		t.Fatalf("second step: %+v", d2)
	}
	if !w.Clock().Paused || !w.Snapshot().Clock.Paused {
		t.Fatal("world not paused")
	}
	d3 := w.Step()
	if w.Now().String() != "23:59:59" || d3.SimTime != "23:59:59" || d3.Seq != 3 || d3.Clock != nil {
		t.Fatalf("third step advanced or repeated clock: %+v", d3)
	}
}

func TestDeterministicSameSeed(t *testing.T) {
	run := func() [][]byte {
		w := newWorld(t, contracts.Weekday, "05:00:00")
		var out [][]byte
		for _, d := range runUntil(w, simtime.DayEnd) {
			b, err := json.Marshal(d)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			out = append(out, b)
		}
		return out
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatalf("lengths %d vs %d", len(a), len(b))
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			t.Fatalf("delta %d differs:\n%s\n%s", i, a[i], b[i])
		}
	}
}
