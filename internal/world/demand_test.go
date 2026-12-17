package world

import (
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

type loadTrace struct {
	arriving      float64
	firstDoorOpen float64
	sawDoorsOpen  bool
	lastOpen      float64
	lastBoard     float64
	departing     float64
	sawDeparting  bool
	boarded       int
}

func TestSIM11_LoadOnDoorsOpenAndDeparture(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "05:00:00")
	capacity := float64(w.p.A.TrainCapacity.Value)
	tr := map[int]*loadTrace{}
	for w.Now() < simtime.DayEnd {
		w.Step()
		for _, lt := range w.cur.trains {
			load := w.runs[lt.idx].load
			if load < 0 || load > 1 || lt.t.Load < 0 || lt.t.Load > 1 {
				t.Fatalf("%s %s load %v", w.Now(), lt.t.Id, load)
			}
			lg := tr[lt.idx]
			if lg == nil {
				lg = &loadTrace{}
				tr[lt.idx] = lg
			}
			switch lt.t.State {
			case contracts.Arriving:
				lg.arriving = load
			case contracts.DoorsOpen:
				if !lg.sawDoorsOpen {
					lg.sawDoorsOpen = true
					lg.firstDoorOpen = load
				} else if load > lg.lastOpen {
					t.Fatalf("%s %s load rose during doors_open", w.Now(), lt.t.Id)
				}
				lg.lastOpen = load
			case contracts.Boarding:
				if load < lg.lastBoard {
					t.Fatalf("%s %s load fell during boarding", w.Now(), lt.t.Id)
				}
				lg.lastBoard = load
			case contracts.Departing:
				if !lg.sawDeparting {
					lg.sawDeparting = true
					lg.departing = load
					lg.boarded = w.boarded(lt.idx)
					if lt.t.Load != round2(float64(lg.boarded)/capacity) {
						t.Fatalf("%s rendered load %v, boarded %d", lt.t.Id, lt.t.Load, lg.boarded)
					}
				}
			}
		}
	}
	if len(tr) != 142 {
		t.Fatalf("traced %d trains, want 142", len(tr))
	}
	pre := preStart(t, contracts.Weekday)
	boardedAny := 0
	for i, lg := range tr {
		if !lg.sawDoorsOpen || !lg.sawDeparting {
			t.Fatalf("run %d missed doors_open or departing", i)
		}
		if i >= pre && (lg.arriving <= 0 || lg.firstDoorOpen >= lg.arriving) {
			t.Errorf("run %d: load at first doors_open %v, at arriving %v", i, lg.firstDoorOpen, lg.arriving)
		}
		if lg.lastOpen != 0 {
			t.Errorf("run %d: load %v at end of doors_open, want 0", i, lg.lastOpen)
		}
		if lg.departing != float64(lg.boarded)/capacity {
			t.Errorf("run %d: departing load %v, boarded %d", i, lg.departing, lg.boarded)
		}
		if lg.boarded > 0 {
			boardedAny++
		}
	}
	if boardedAny < len(tr)/2 {
		t.Fatalf("only %d of %d trains boarded anyone", boardedAny, len(tr))
	}
}

func TestSIM12_DailyTotalInRange(t *testing.T) {
	for _, tc := range days {
		t.Run(string(tc.day), func(t *testing.T) {
			w := newWorld(t, tc.day, "05:00:00")
			runUntil(w, simtime.DayEnd)
			total := w.totals.entries + w.totals.alighted
			r := w.p.A.DailyRange.Value[tc.day]
			t.Logf("%s: entries %d alighted %d total %d (range %v)", tc.day, w.totals.entries, w.totals.alighted, total, r)
			if total < r[0] || total > r[1] {
				t.Fatalf("total %d outside %v", total, r)
			}
		})
	}
}
