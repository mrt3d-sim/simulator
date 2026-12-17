package world

import (
	"reflect"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// trainsetAt is the trainset of the departure scheduled at sched.
func trainsetAt(t *testing.T, w *World, sched string) string {
	t.Helper()
	for _, r := range w.runs {
		if r.dep.Time.String() == sched {
			return r.dep.Trainset
		}
	}
	t.Fatalf("no departure at %s", sched)
	return ""
}

func assertNextDepartures(t *testing.T, w *World) {
	t.Helper()
	for _, p := range w.Snapshot().Platforms {
		if p.NextDeparture == nil {
			continue
		}
		if _, err := simtime.Parse(*p.NextDeparture); err != nil {
			t.Fatalf("%s track %d: next_departure breaks the SimTime pattern (SIM-26): %v", w.Now(), p.Track, err)
		}
	}
}

// finishDay steps w to 23:59:59, checks next_departure every second and that every train left,
// and returns the actual departure by scheduled time.
func finishDay(t *testing.T, w *World) map[contracts.SimTime]contracts.SimTime {
	t.Helper()
	actual := map[contracts.SimTime]contracts.SimTime{}
	assertNextDepartures(t, w)
	for w.Now() < simtime.DayEnd {
		if d := w.Step(); d.Departures != nil {
			for _, dep := range *d.Departures {
				actual[dep.Scheduled] = dep.Actual
			}
		}
		assertNextDepartures(t, w)
	}
	for _, r := range w.runs {
		if !r.departed {
			t.Fatalf("departure %s never left", r.dep.Time)
		}
	}
	return actual
}

// Decision 112: a delay that pushes any departure past 23:59:59 is rejected, never capped. A held
// train leaves 191 s after the one ahead on its track; 23:07:30 and 23:31:30 share a track.
func TestSIM17_DelayPastServiceEnd(t *testing.T) {
	type delay struct {
		sched   string
		minutes int
		reject  bool
	}
	tests := []struct {
		name   string
		delays []delay
		want   map[contracts.SimTime]contracts.SimTime
	}{
		{"last train +60", []delay{{"23:31:30", 60, true}}, map[contracts.SimTime]contracts.SimTime{"23:31:30": "23:31:30"}},
		{"last train +29", []delay{{"23:31:30", 29, true}}, map[contracts.SimTime]contracts.SimTime{"23:31:30": "23:31:30"}},
		{"last train +28", []delay{{"23:31:30", 28, false}}, map[contracts.SimTime]contracts.SimTime{"23:31:30": "23:59:30"}},
		{"knock-on past the end", []delay{{"23:07:30", 50, true}}, map[contracts.SimTime]contracts.SimTime{"23:07:30": "23:07:30", "23:31:30": "23:31:30"}},
		{"knock-on within the day", []delay{{"23:07:30", 49, false}}, map[contracts.SimTime]contracts.SimTime{"23:07:30": "23:56:30", "23:31:30": "23:59:41"}},
		{"stacked, both fit", []delay{{"23:07:30", 49, false}, {"23:31:30", 28, false}}, map[contracts.SimTime]contracts.SimTime{"23:07:30": "23:56:30", "23:31:30": "23:59:41"}},
		{"stacked, second rejected, first kept", []delay{{"23:07:30", 49, false}, {"23:31:30", 29, true}}, map[contracts.SimTime]contracts.SimTime{"23:07:30": "23:56:30", "23:31:30": "23:59:41"}},
		{"stacked, earlier train added last", []delay{{"23:31:30", 28, false}, {"23:07:30", 50, true}}, map[contracts.SimTime]contracts.SimTime{"23:07:30": "23:07:30", "23:31:30": "23:59:30"}},
	}
	for _, mode := range []contracts.ClockMode{contracts.Simulated, contracts.Realtime} {
		for _, tc := range tests {
			t.Run(string(mode)+"/"+tc.name, func(t *testing.T) {
				p := testParams(t, contracts.Weekday, "22:50:00")
				p.Mode = mode
				if mode == contracts.Realtime {
					p.WallClock = (&wall{at(t, "2026-12-17T22:50:00+07:00")}).now
				}
				w, err := New(p)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range tc.delays {
					body := delayCmd(d.minutes, trainsetAt(t, w, d.sched))
					if d.reject {
						mustReject(t, w, body, contracts.ReasonKeyDelayPastServiceEnd)
					} else {
						mustAck(t, w, body)
					}
				}
				got := finishDay(t, w)
				for sched, actual := range tc.want {
					if got[sched] != actual {
						t.Errorf("departure %s left at %s, want %s", sched, got[sched], actual)
					}
				}
			})
		}
	}
}

func TestSIM17_DelayToExactlyServiceEnd(t *testing.T) {
	p := testParams(t, contracts.Weekday, "23:20:00")
	p.Timetables[contracts.Weekday] = []simtime.T{mustT(t, "23:31:59")}
	w, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	mustAck(t, w, delayCmd(28, ""))
	if got := finishDay(t, w)["23:31:59"]; got != "23:59:59" {
		t.Fatalf("left at %s, want 23:59:59", got)
	}
}

// A rejected delay leaves no trace: the same commands and the rest of the day give the same output.
func TestSIM17_RejectedDelayChangesNothing(t *testing.T) {
	run := func(reject bool) (Result, []contracts.Delta) {
		w := newWorld(t, contracts.Weekday, "23:10:00")
		if reject {
			mustReject(t, w, delayCmd(60, trainsetAt(t, w, "23:31:30")), contracts.ReasonKeyDelayPastServiceEnd)
		}
		r := mustAck(t, w, delayCmd(5, trainsetAt(t, w, "23:31:30")))
		return r, runUntil(w, simtime.DayEnd)
	}
	wantAck, wantDeltas := run(false)
	gotAck, gotDeltas := run(true)
	if !reflect.DeepEqual(gotAck, wantAck) || !reflect.DeepEqual(gotDeltas, wantDeltas) {
		t.Fatal("a rejected delay changed the world")
	}
}

func TestSIM17_EarlierReasonsWinOverServiceEnd(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "23:25:00")
	mustReject(t, w, delayCmd(60, "TS-99"), contracts.ReasonKeyUnknownTrain)
	mustAck(t, w, delayCmd(1, ""))
	mustReject(t, w, delayCmd(60, ""), contracts.ReasonKeyIncidentAlreadyActive)
	late := newWorld(t, contracts.Weekday, "23:40:00")
	mustReject(t, late, delayCmd(60, ""), contracts.ReasonKeyNoUpcomingDeparture)
}

// Every delay length is tried on every remaining train while the evening runs; whatever is
// accepted must leave every departure inside the day.
func TestSIM26_DelaysNeverBreakNextDeparture(t *testing.T) {
	for _, day := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		t.Run(string(day), func(t *testing.T) {
			w := newWorld(t, day, "22:30:00")
			acks, rejects := 0, 0
			for m := maxDelayMinutes; w.Now() < simtime.DayEnd; m-- {
				if m < minDelayMinutes {
					m = maxDelayMinutes
				}
				for i := w.lo; i < len(w.runs); i++ {
					r := w.Apply(cmd(t, delayCmd(m, w.runs[i].dep.Trainset)))
					switch {
					case r.Ack != nil:
						acks++
					case r.Reject.Reason == contracts.ReasonKeyDelayPastServiceEnd:
						rejects++
					}
					assertNextDepartures(t, w)
				}
				for range 60 {
					if w.Now() < simtime.DayEnd {
						w.Step()
						assertNextDepartures(t, w)
					}
				}
			}
			finishDay(t, w)
			if acks == 0 || rejects == 0 {
				t.Fatalf("%d accepted, %d rejected: want both", acks, rejects)
			}
		})
	}
}
