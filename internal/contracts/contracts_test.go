package contracts

import (
	"encoding/json"
	"reflect"
	"testing"
)

const bundaranHiMorning = `{
  "type": "snapshot", "seq": 1042, "station_id": "BHI", "sim_time": "07:29:05",
  "emitted_at": "2026-11-20T02:14:31Z",
  "clock": {"day_type": "weekday", "multiplier": 1, "paused": false, "seed": 42},
  "trains": [
    {"id": "TS-07", "state": "doors_closed", "track": 1, "load": 0.62, "delay_s": 0, "position_m": 150, "scheduled_departure": "07:29:10"},
    {"id": "TS-08", "state": "approaching", "track": 2, "load": 0.18, "delay_s": 0, "position_m": 420, "scheduled_departure": "07:34:10"}
  ],
  "platforms": [
    {"track": 1, "waiting": 136, "occupancy": 0.68, "crowd_level": "busy", "next_departure": "07:29:10"},
    {"track": 2, "waiting": 31, "occupancy": 0.16, "crowd_level": "normal", "next_departure": "07:34:10"}
  ],
  "facilities": [
    {"id": "ESC-P1", "status": "in_service"},
    {"id": "ESC-P2", "status": "out_of_service", "incident_id": "inc-0001"},
    {"id": "LFT-1", "status": "in_service"}
  ],
  "alerts": [
    {"id": "alr-0001", "key": "alert.facility_out_of_service", "params": {"facility_id": "ESC-P2"},
     "severity": "warning", "subject": {"kind": "facility", "id": "ESC-P2"},
     "raised_at": "07:20:00", "incident_id": "inc-0001"}
  ],
  "incidents": [
    {"id": "inc-0001", "type": "facility_out_of_service", "facility_id": "ESC-P2", "started_at": "07:20:00"}
  ],
  "recent_departures": [
    {"train_id": "TS-05", "track": 1, "scheduled": "07:19:10", "actual": "07:19:14"},
    {"train_id": "TS-06", "track": 2, "scheduled": "07:24:10", "actual": "07:24:10"}
  ]
}`

func TestNFR15_GeneratedTypesRoundTrip(t *testing.T) {
	var snap Snapshot
	if err := json.Unmarshal([]byte(bundaranHiMorning), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	out, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var want, got map[string]any
	if err := json.Unmarshal([]byte(bundaranHiMorning), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("round trip mismatch\nwant %v\ngot  %v", want, got)
	}
}

func TestNFR15_CommandUnion(t *testing.T) {
	raw := `{"correlation_id":"8e9f0a1b-2c3d-4e5f-a6b7-c8d9e0f1a2b3","command":"reset","seed":42,"day_type":"weekday","time":"06:55:00","multiplier":1}`
	var cmd Command
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	v, err := cmd.ValueByDiscriminator()
	if err != nil {
		t.Fatalf("discriminator: %v", err)
	}
	reset, ok := v.(ResetCommand)
	if !ok {
		t.Fatalf("got %T, want ResetCommand", v)
	}
	if reset.Seed != 42 {
		t.Fatalf("seed = %d, want 42", reset.Seed)
	}
}
