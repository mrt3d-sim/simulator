package command

import (
	"strings"
	"testing"

	"github.com/mrt3d-sim/simulator/internal/contracts"
)

const corr = "3f6b2a1c-8d4e-4f0a-9b7c-1e2d3c4b5a60"

func body(rest string) string {
	if rest == "" {
		return `{"correlation_id":"` + corr + `"}`
	}
	return `{"correlation_id":"` + corr + `",` + rest + `}`
}

func TestDecodeCommands(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		corr     string
		replyTo  string
		wantDrop bool
		wantName contracts.CommandName
		reason   contracts.ReasonKey
	}{
		{name: "bad json", body: `{`, corr: corr, replyTo: "q", wantDrop: true},
		{name: "not an object", body: `[1]`, corr: corr, replyTo: "q", wantDrop: true},
		{name: "unknown command", body: `{"command":"explode"}`, corr: corr, replyTo: "q", wantDrop: true},
		{name: "missing command", body: body(``), corr: corr, replyTo: "q", wantDrop: true},
		{name: "command not string", body: body(`"command":7`), corr: corr, replyTo: "q", wantDrop: true},
		{name: "empty reply_to", body: body(`"command":"pause"`), corr: corr, replyTo: "", wantDrop: true},
		{name: "empty correlation_id", body: body(`"command":"pause"`), corr: "", replyTo: "q", wantDrop: true},
		{name: "correlation_id not uuid", body: `{"correlation_id":"x","command":"pause"}`, corr: "x", replyTo: "q", wantDrop: true},
		{name: "property differs from payload", body: body(`"command":"pause"`), corr: "00000000-0000-4000-8000-000000000001", replyTo: "q",
			wantName: contracts.CommandNamePause, reason: contracts.ReasonKeyInvalidRequest},
		{name: "payload id missing", body: `{"command":"pause"}`, corr: corr, replyTo: "q",
			wantName: contracts.CommandNamePause, reason: contracts.ReasonKeyInvalidRequest},
		{name: "set_speed string multiplier", body: body(`"command":"set_speed","multiplier":"ten"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetSpeed, reason: contracts.ReasonKeyInvalidRequest},
		{name: "set_speed fractional", body: body(`"command":"set_speed","multiplier":1.5`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetSpeed, reason: contracts.ReasonKeyInvalidRequest},
		{name: "set_speed missing multiplier", body: body(`"command":"set_speed"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetSpeed, reason: contracts.ReasonKeyInvalidRequest},
		{name: "set_speed 61 left to world", body: body(`"command":"set_speed","multiplier":61`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetSpeed},
		{name: "set_speed 0 left to world", body: body(`"command":"set_speed","multiplier":0`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetSpeed},
		{name: "pause", body: body(`"command":"pause"`), corr: corr, replyTo: "q", wantName: contracts.CommandNamePause},
		{name: "pause extra field", body: body(`"command":"pause","x":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNamePause, reason: contracts.ReasonKeyInvalidRequest},
		{name: "resume", body: body(`"command":"resume"`), corr: corr, replyTo: "q", wantName: contracts.CommandNameResume},
		{name: "return_to_realtime", body: body(`"command":"return_to_realtime"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReturnToRealtime},
		{name: "return_to_realtime extra field", body: body(`"command":"return_to_realtime","x":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReturnToRealtime, reason: contracts.ReasonKeyInvalidRequest},
		{name: "jump ok", body: body(`"command":"jump","time":"17:30:00"`), corr: corr, replyTo: "q", wantName: contracts.CommandNameJump},
		{name: "jump out of range left to world", body: body(`"command":"jump","time":"03:00:00"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameJump},
		{name: "jump bad format", body: body(`"command":"jump","time":"5pm"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameJump, reason: contracts.ReasonKeyInvalidRequest},
		{name: "jump missing time", body: body(`"command":"jump"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameJump, reason: contracts.ReasonKeyInvalidRequest},
		{name: "set_day_type ok", body: body(`"command":"set_day_type","day_type":"weekend_holiday"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetDayType},
		{name: "set_day_type bad enum", body: body(`"command":"set_day_type","day_type":"friday"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameSetDayType, reason: contracts.ReasonKeyInvalidRequest},
		{name: "inject facility ok", body: body(`"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"ESC-P2"}`),
			corr: corr, replyTo: "q", wantName: contracts.CommandNameInjectIncident},
		{name: "inject delay ok", body: body(`"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":5,"train_id":"TS-01"}`),
			corr: corr, replyTo: "q", wantName: contracts.CommandNameInjectIncident},
		{name: "inject unknown facility left to world", body: body(`"command":"inject_incident","incident":{"type":"facility_out_of_service","facility_id":"NOPE-1"}`),
			corr: corr, replyTo: "q", wantName: contracts.CommandNameInjectIncident},
		{name: "inject missing incident", body: body(`"command":"inject_incident"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameInjectIncident, reason: contracts.ReasonKeyInvalidRequest},
		{name: "inject unknown incident type", body: body(`"command":"inject_incident","incident":{"type":"fire"}`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameInjectIncident, reason: contracts.ReasonKeyInvalidRequest},
		{name: "inject facility missing id", body: body(`"command":"inject_incident","incident":{"type":"facility_out_of_service"}`),
			corr: corr, replyTo: "q", wantName: contracts.CommandNameInjectIncident, reason: contracts.ReasonKeyInvalidRequest},
		{name: "inject delay string minutes", body: body(`"command":"inject_incident","incident":{"type":"train_delay","delay_minutes":"5"}`),
			corr: corr, replyTo: "q", wantName: contracts.CommandNameInjectIncident, reason: contracts.ReasonKeyInvalidRequest},
		{name: "clear_incident ok", body: body(`"command":"clear_incident","incident_id":"inc-0001"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameClearIncident},
		{name: "clear_incident missing id", body: body(`"command":"clear_incident"`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameClearIncident, reason: contracts.ReasonKeyInvalidRequest},
		{name: "reset ok", body: body(`"command":"reset","seed":7,"day_type":"weekday","time":"06:55:00","multiplier":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReset},
		{name: "reset without seed", body: body(`"command":"reset","day_type":"weekday","time":"06:55:00","multiplier":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReset, reason: contracts.ReasonKeyInvalidRequest},
		{name: "reset negative seed", body: body(`"command":"reset","seed":-1,"day_type":"weekday","time":"06:55:00","multiplier":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReset, reason: contracts.ReasonKeyInvalidRequest},
		{name: "reset huge seed", body: body(`"command":"reset","seed":99999999999999999999,"day_type":"weekday","time":"06:55:00","multiplier":1`), corr: corr, replyTo: "q",
			wantName: contracts.CommandNameReset, reason: contracts.ReasonKeyInvalidRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, name, reason, err := Decode([]byte(tc.body), tc.corr, tc.replyTo)
			if tc.wantDrop {
				if err == nil {
					t.Fatalf("want drop error, got name=%q reason=%q", name, reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if name != tc.wantName {
				t.Fatalf("name = %q, want %q", name, tc.wantName)
			}
			if reason != tc.reason {
				t.Fatalf("reason = %q, want %q", reason, tc.reason)
			}
			if reason == "" {
				d, err := cmd.Discriminator()
				if err != nil || d != string(tc.wantName) {
					t.Fatalf("cmd discriminator = %q, %v", d, err)
				}
			}
		})
	}
}

func TestDecodeCorrelationCaseInsensitive(t *testing.T) {
	_, _, reason, err := Decode([]byte(body(`"command":"pause"`)), strings.ToUpper(corr), "q")
	if err != nil || reason != "" {
		t.Fatalf("got reason=%q err=%v", reason, err)
	}
}
