package schema

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/testenv"
	"github.com/mrt3d-sim/simulator/internal/world"
)

func loadValidator(t *testing.T) *Validator {
	t.Helper()
	v, err := Load(testenv.ContractsDir(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return v
}

type example struct {
	message string
	schema  string
	payload any
}

func asyncExamples(t *testing.T) []example {
	t.Helper()
	doc, err := readYAML(filepath.Join(testenv.ContractsDir(t), "asyncapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var out []example
	for name, m := range dig(doc, "components", "messages").(map[string]any) {
		ref, _ := dig(m, "payload", "schema", "$ref").(string)
		sch := ref[strings.LastIndex(ref, "/")+1:]
		exs, _ := dig(m, "examples").([]any)
		for _, e := range exs {
			out = append(out, example{name, sch, dig(e, "payload")})
		}
	}
	if len(out) == 0 {
		t.Fatal("no examples found")
	}
	return out
}

func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSIM26_ContractExamplesValidate(t *testing.T) {
	v := loadValidator(t)
	for _, ex := range asyncExamples(t) {
		t.Run(ex.message, func(t *testing.T) {
			if err := v.Validate(ex.schema, mustJSON(t, ex.payload)); err != nil {
				t.Fatalf("example invalid: %v", err)
			}
			switch ex.schema {
			case "Snapshot", "Delta":
				if err := v.Event(mustJSON(t, ex.payload)); err != nil {
					t.Fatalf("Event: %v", err)
				}
			case "CommandAck", "CommandReject":
				if err := v.Reply(mustJSON(t, ex.payload)); err != nil {
					t.Fatalf("Reply: %v", err)
				}
			}
		})
	}
}

func TestSIM26_MutationsFail(t *testing.T) {
	v := loadValidator(t)
	var snap, delta, ack map[string]any
	for _, ex := range asyncExamples(t) {
		switch ex.schema {
		case "Snapshot":
			snap = ex.payload.(map[string]any)
		case "Delta":
			if m := ex.payload.(map[string]any); m["alerts"] != nil {
				delta = m
			}
		case "CommandAck":
			ack = ex.payload.(map[string]any)
		}
	}
	clone := func(m map[string]any) map[string]any {
		var out map[string]any
		if err := json.Unmarshal(mustJSON(t, m), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	tests := []struct {
		name  string
		mut   func() []byte
		reply bool
	}{
		{"occupancy string", func() []byte {
			m := clone(snap)
			m["platforms"].([]any)[0].(map[string]any)["occupancy"] = "high"
			return mustJSON(t, m)
		}, false},
		{"alert text field", func() []byte {
			m := clone(delta)
			m["alerts"].([]any)[0].(map[string]any)["text"] = "Escalator rusak"
			return mustJSON(t, m)
		}, false},
		{"bad emitted_at", func() []byte {
			m := clone(snap)
			m["emitted_at"] = "yesterday"
			return mustJSON(t, m)
		}, false},
		{"bad correlation uuid", func() []byte {
			m := clone(ack)
			m["correlation_id"] = "not-a-uuid"
			return mustJSON(t, m)
		}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.reply {
				err = v.Reply(tc.mut())
			} else {
				err = v.Event(tc.mut())
			}
			if err == nil {
				t.Fatal("mutated payload validated")
			}
		})
	}
}

func TestSIM19_NoSentenceField(t *testing.T) {
	v := loadValidator(t)
	raw := `{"type":"delta","seq":1,"station_id":"BHI","sim_time":"07:00:00","emitted_at":"2026-11-20T02:00:00Z",
	"alerts":[{"id":"alr-0001","key":"alert.platform_crowded","severity":"warning","params":{"track":"1"},
	"message":"Peron 1 penuh"}]}`
	err := v.Event([]byte(raw))
	if err == nil {
		t.Fatal("alert with message field passed Event")
	}
}

func newWorld(t testing.TB) *world.World {
	t.Helper()
	a, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	tts := map[contracts.DayType][]simtime.T{}
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		tt, err := seed.Timetable(d)
		if err != nil {
			t.Fatal(err)
		}
		tts[d] = tt
	}
	fs, err := seed.Facilities()
	if err != nil {
		t.Fatal(err)
	}
	st, err := simtime.Parse("07:00:00")
	if err != nil {
		t.Fatal(err)
	}
	w, err := world.New(world.Params{Seed: 42, DayType: contracts.Weekday, Start: st, Multiplier: 1, A: a, Timetables: tts, Facilities: fs})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func cmdOf(t testing.TB, body string) contracts.Command {
	t.Helper()
	var c contracts.Command
	if err := c.UnmarshalJSON([]byte(body)); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSIM26_TenMinuteRunValidates(t *testing.T) {
	v := loadValidator(t)
	w := newWorld(t)
	fixed := time.Date(2026, 11, 20, 2, 0, 0, 0, time.UTC)
	violations := 0
	check := func(label string, err error) {
		if err != nil {
			violations++
			t.Errorf("%s: %v", label, err)
		}
	}
	event := func(label string, v2 any) {
		check(label, v.Event(mustJSON(t, v2)))
	}
	reply := func(label string, r world.Result) {
		switch {
		case r.Ack != nil:
			check(label, v.Reply(mustJSON(t, r.Ack)))
		case r.Reject != nil:
			check(label, v.Reply(mustJSON(t, r.Reject)))
		default:
			t.Errorf("%s: empty result", label)
		}
		if r.Delta != nil {
			r.Delta.EmittedAt = fixed
			event(label+" delta", r.Delta)
		}
	}
	snap := w.Snapshot()
	snap.EmittedAt = fixed
	event("initial snapshot", snap)

	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	script := map[int][]string{
		100: {
			fmt.Sprintf(`{"correlation_id":%q,"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}}`, id(1)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}}`, id(2)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"set_speed","multiplier":10}`, id(3)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"set_speed","multiplier":61}`, id(4)),
		},
		200: {
			fmt.Sprintf(`{"correlation_id":%q,"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":3}}`, id(5)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"clear_incident","incident_id":"inc-0001"}`, id(6)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"clear_incident","incident_id":"inc-9999"}`, id(7)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"pause"}`, id(8)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"resume"}`, id(9)),
		},
		300: {
			fmt.Sprintf(`{"correlation_id":%q,"command":"set_day_type","day_type":"weekend_holiday"}`, id(10)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"jump","time":"08:00:00"}`, id(11)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"jump","time":"03:00:00"}`, id(12)),
		},
		400: {
			fmt.Sprintf(`{"correlation_id":%q,"command":"reset","seed":7,"day_type":"weekday","time":"07:30:00","multiplier":1}`, id(13)),
			fmt.Sprintf(`{"correlation_id":%q,"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"NOPE-1"}}`, id(14)),
		},
	}
	acks, rejects := 0, 0
	for i := 1; i <= 600; i++ {
		d := w.Step()
		d.EmittedAt = fixed
		event(fmt.Sprintf("delta step %d", i), d)
		if i%5 == 0 {
			s := w.Snapshot()
			s.EmittedAt = fixed
			event(fmt.Sprintf("snapshot step %d", i), s)
		}
		for _, body := range script[i] {
			r := w.Apply(cmdOf(t, body))
			if r.Ack != nil {
				acks++
			}
			if r.Reject != nil {
				rejects++
			}
			reply(fmt.Sprintf("step %d %s", i, body), r)
		}
	}
	if acks == 0 || rejects == 0 {
		t.Fatalf("script must cover both paths: acks=%d rejects=%d", acks, rejects)
	}
	if violations != 0 {
		t.Fatalf("%d violations", violations)
	}
}
