package world

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

const testCorrelation = "6f7a8b9c-0d1e-4f2a-9b3c-5d6e7f8a9b0c"

// cmd parses a command from a JSON body without correlation_id; the test correlation is added.
func cmd(t testing.TB, body string) contracts.Command {
	t.Helper()
	raw := fmt.Sprintf(`{"correlation_id":%q,%s}`, testCorrelation, body)
	var c contracts.Command
	if err := c.UnmarshalJSON([]byte(raw)); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	return c
}

func mustAck(t testing.TB, w *World, body string) Result {
	t.Helper()
	before := w.Seq()
	r := w.Apply(cmd(t, body))
	if r.Ack == nil || r.Reject != nil || r.Delta == nil {
		t.Fatalf("%s: want ack, got ack=%v reject=%+v delta=%v", body, r.Ack, r.Reject, r.Delta != nil)
	}
	if r.Ack.Status != contracts.CommandAckStatusAck || r.Ack.CorrelationId.String() != testCorrelation {
		t.Fatalf("%s: bad ack %+v", body, *r.Ack)
	}
	if r.Ack.Seq == nil || *r.Ack.Seq != r.Delta.Seq || r.Delta.Seq != before+1 || w.Seq() != before+1 {
		t.Fatalf("%s: ack seq %v, delta seq %d, before %d, now %d", body, r.Ack.Seq, r.Delta.Seq, before, w.Seq())
	}
	if r.Delta.Clock == nil || *r.Delta.Clock != w.Clock() {
		t.Fatalf("%s: command delta clock %v, want %v", body, r.Delta.Clock, w.Clock())
	}
	if r.Delta.SimTime != w.Now().String() {
		t.Fatalf("%s: command delta sim_time %s, want %s", body, r.Delta.SimTime, w.Now())
	}
	return r
}

func mustReject(t testing.TB, w *World, body string, reason contracts.ReasonKey) {
	t.Helper()
	before := w.Seq()
	snap := w.Snapshot()
	r := w.Apply(cmd(t, body))
	if r.Reject == nil || r.Ack != nil || r.Delta != nil {
		t.Fatalf("%s: want reject %s, got ack=%+v reject=%+v", body, reason, r.Ack, r.Reject)
	}
	if r.Reject.Reason != reason || r.Reject.Status != contracts.Reject || r.Reject.CorrelationId.String() != testCorrelation {
		t.Fatalf("%s: reject %+v, want reason %s", body, *r.Reject, reason)
	}
	if w.Seq() != before {
		t.Fatalf("%s: seq changed on reject: %d -> %d", body, before, w.Seq())
	}
	if !reflect.DeepEqual(snap, w.Snapshot()) {
		t.Fatalf("%s: reject changed the world", body)
	}
}

func TestSIM02_SpeedRange(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	for _, m := range []int{0, 61, -1} {
		mustReject(t, w, fmt.Sprintf(`"command":"set_speed","multiplier":%d`, m), contracts.ReasonKeySpeedOutOfRange)
	}
	for _, m := range []int{1, 10, 60} {
		r := mustAck(t, w, fmt.Sprintf(`"command":"set_speed","multiplier":%d`, m))
		if w.Clock().Multiplier != m || r.Ack.Command != contracts.CommandNameSetSpeed || r.Ack.IncidentId != nil {
			t.Fatalf("multiplier %d: clock %+v ack %+v", m, w.Clock(), *r.Ack)
		}
	}
}

func TestSIM03_PauseFreezesState(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	runUntil(w, mustT(t, "07:10:00"))
	mustAck(t, w, `"command":"pause"`)
	if !w.Clock().Paused {
		t.Fatal("pause did not set clock.paused")
	}
	before := w.Snapshot()
	mustAck(t, w, `"command":"pause"`)
	r := mustAck(t, w, `"command":"resume"`)
	if w.Clock().Paused || r.Delta.Clock.Paused {
		t.Fatal("resume did not clear clock.paused")
	}
	mustAck(t, w, `"command":"pause"`)
	after := w.Snapshot()
	before.Seq, after.Seq = 0, 0
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("pause/resume without Step changed state:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestSIM04_Jump(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "05:00:00")
	runUntil(w, mustT(t, "08:30:00"))
	prev := w.Snapshot()
	r := mustAck(t, w, `"command":"jump","time":"07:00:00"`)
	if w.Now() != mustT(t, "07:00:00") || r.Delta.SimTime != "07:00:00" {
		t.Fatalf("now %s, delta %s", w.Now(), r.Delta.SimTime)
	}
	fresh := newWorld(t, contracts.Weekday, "07:00:00").Snapshot()
	got := w.Snapshot()
	if !reflect.DeepEqual(got.Trains, fresh.Trains) {
		t.Fatalf("trains after jump differ from fresh world:\n%+v\n%+v", got.Trains, fresh.Trains)
	}
	live := map[contracts.TrainId]bool{}
	for _, tr := range fresh.Trains {
		live[tr.Id] = true
	}
	removed := map[contracts.TrainId]bool{}
	if r.Delta.TrainsRemoved != nil {
		for _, id := range *r.Delta.TrainsRemoved {
			removed[id] = true
		}
	}
	n := 0
	for _, tr := range prev.Trains {
		if !live[tr.Id] {
			n++
			if !removed[tr.Id] {
				t.Errorf("train %s live at 08:30 but not at 07:00 is missing from trains_removed", tr.Id)
			}
		}
	}
	if n == 0 {
		t.Fatal("vacuous: every 08:30 trainset is live at 07:00")
	}
	mustReject(t, w, `"command":"jump","time":"04:59:59"`, contracts.ReasonKeyTimeOutOfRange)
	mustReject(t, w, `"command":"jump","time":"24:00:00"`, contracts.ReasonKeyTimeOutOfRange)

	mustAck(t, w, `"command":"pause"`)
	mustAck(t, w, `"command":"jump","time":"09:00:00"`)
	if !w.Clock().Paused {
		t.Fatal("jump while paused must stay paused")
	}
}

func TestSIM05_DayTypeSwitch(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "05:00:00")
	mustAck(t, w, `"command":"set_day_type","day_type":"weekend_holiday"`)
	if w.Clock().DayType != contracts.WeekendHoliday || w.Now() != simtime.DayStart {
		t.Fatalf("clock %+v at %s", w.Clock(), w.Now())
	}
	want, err := seed.Timetable(contracts.WeekendHoliday)
	if err != nil {
		t.Fatal(err)
	}
	var got []contracts.SimTime
	for _, d := range runUntil(w, simtime.DayEnd) {
		if d.Departures != nil {
			for _, dep := range *d.Departures {
				got = append(got, dep.Scheduled)
				if dep.Actual != dep.Scheduled {
					t.Errorf("departure %s actual %s", dep.Scheduled, dep.Actual)
				}
			}
		}
	}
	if len(got) != 109 || len(want) != 109 {
		t.Fatalf("got %d departures, csv %d, want 109", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i].String() {
			t.Fatalf("departure %d: %s, want %s", i, got[i], want[i])
		}
	}
	mustAck(t, w, `"command":"set_day_type","day_type":"weekend_holiday"`)
	mustReject(t, w, `"command":"set_day_type","day_type":"holiday"`, contracts.ReasonKeyInvalidRequest)
}

func TestResetCommand(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	mustAck(t, w, `"command":"pause"`)
	mustReject(t, w, `"command":"reset","seed":7,"day_type":"weekday","time":"04:00:00","multiplier":1`, contracts.ReasonKeyTimeOutOfRange)
	mustReject(t, w, `"command":"reset","seed":7,"day_type":"weekday","time":"06:00:00","multiplier":61`, contracts.ReasonKeySpeedOutOfRange)
	mustReject(t, w, `"command":"reset","seed":-1,"day_type":"weekday","time":"06:00:00","multiplier":1`, contracts.ReasonKeyInvalidRequest)
	mustReject(t, w, `"command":"reset","seed":7,"day_type":"x","time":"06:00:00","multiplier":1`, contracts.ReasonKeyInvalidRequest)
	mustAck(t, w, `"command":"reset","seed":7,"day_type":"weekend_holiday","time":"10:00:00","multiplier":5`)
	want := contracts.Clock{DayType: contracts.WeekendHoliday, Multiplier: 5, Seed: 7, Mode: w.Clock().Mode}
	if w.Clock() != want || w.Now() != mustT(t, "10:00:00") {
		t.Fatalf("clock %+v at %s, want %+v at 10:00:00", w.Clock(), w.Now(), want)
	}
	p := testParams(t, contracts.WeekendHoliday, "10:00:00")
	p.Seed, p.Multiplier = 7, 5
	fresh, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, exp := w.Snapshot(), fresh.Snapshot(); !reflect.DeepEqual(got.Trains, exp.Trains) || !reflect.DeepEqual(got.Platforms, exp.Platforms) {
		t.Fatal("reset world differs from a fresh world with the same parameters")
	}
}

func TestSeqNeverDecreases(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	last := w.Seq()
	check := func(s int64) {
		t.Helper()
		if s <= last {
			t.Fatalf("seq %d after %d", s, last)
		}
		last = s
	}
	for _, body := range []string{
		`"command":"jump","time":"06:00:00"`,
		`"command":"reset","seed":3,"day_type":"weekday","time":"05:00:00","multiplier":1`,
		`"command":"set_day_type","day_type":"weekend_holiday"`,
		`"command":"jump","time":"22:00:00"`,
	} {
		for range 30 {
			check(w.Step().Seq)
		}
		check(mustAck(t, w, body).Delta.Seq)
	}
	check(w.Step().Seq)
}

func TestMalformedCommandsReject(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:00:00")
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":0}`, contracts.ReasonKeyInvalidRequest)
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":61}`, contracts.ReasonKeyInvalidRequest)
	mustReject(t, w, `"command":"inject_incident","incident":{"type":"meteor"}`, contracts.ReasonKeyInvalidRequest)
	mustReject(t, w, `"command":"set_speed","multiplier":"fast"`, contracts.ReasonKeyInvalidRequest)

	before := w.Seq()
	r := w.Apply(cmd(t, `"command":"fly"`))
	if r.Reject == nil || r.Reject.Command != "" || r.Reject.Reason != contracts.ReasonKeyInvalidRequest || r.Delta != nil || w.Seq() != before {
		t.Fatalf("unknown command: %+v", r)
	}
}

// TestSIM04_JumpOntoDepartureSecond: a rebuild landing on a departure second must not re-emit
// that departure in its delta; it is already in recent_departures.
func TestSIM04_JumpOntoDepartureSecond(t *testing.T) {
	w := newWorld(t, contracts.Weekday, "07:01:00")
	runUntil(w, mustT(t, "07:01:10"))
	recent := w.Snapshot().RecentDepartures
	if len(recent) == 0 || recent[len(recent)-1].Actual != "07:01:10" {
		t.Fatalf("setup: no departure at 07:01:10 in %+v", recent)
	}
	for _, body := range []string{
		`"command":"jump","time":"07:01:10"`,
		`"command":"set_day_type","day_type":"weekday"`,
		`"command":"reset","seed":42,"day_type":"weekday","time":"07:01:10","multiplier":1`,
	} {
		if r := mustAck(t, w, body); r.Delta.Departures != nil {
			t.Fatalf("%s: delta re-emits departures %+v", body, *r.Delta.Departures)
		}
		if got := w.Snapshot().RecentDepartures; !reflect.DeepEqual(got, recent) {
			t.Fatalf("%s: recent %+v, want %+v", body, got, recent)
		}
	}
}
