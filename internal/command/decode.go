// Package command decodes AMQP command messages into contract commands (SIM-22).
package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/mrt3d-sim/simulator/internal/contracts"
)

type kind int

const (
	kString kind = iota
	kInteger
	kObject
	kDayType
	kJumpTime
	kSeed
)

var (
	uuidRE     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	jumpTimeRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]$`)
)

// fields lists the required fields (beyond command and correlation_id) of each command; the
// contract sets additionalProperties false, so nothing else is allowed.
var fields = map[contracts.CommandName]map[string]kind{
	contracts.CommandNameSetSpeed:         {"multiplier": kInteger},
	contracts.CommandNamePause:            {},
	contracts.CommandNameResume:           {},
	contracts.CommandNameJump:             {"time": kJumpTime},
	contracts.CommandNameSetDayType:       {"day_type": kDayType},
	contracts.CommandNameInjectIncident:   {"incident": kObject},
	contracts.CommandNameClearIncident:    {"incident_id": kString},
	contracts.CommandNameReturnToRealtime: {},
	contracts.CommandNameReset: {
		"seed": kSeed, "day_type": kDayType, "time": kJumpTime, "multiplier": kInteger,
	},
}

// Decode turns an AMQP command body and its properties into a Command.
//
// A non-nil err means the message must be dropped: bad JSON, unknown or missing command name, or
// an empty or non-UUID correlation_id or empty reply_to (no valid reply exists). Otherwise name is
// the command; reason is ReasonKeyInvalidRequest when the body fails the Command schema for a
// reason other than range (wrong type, missing or extra field, property/payload correlation_id
// mismatch), in which case cmd is zero. Range checks stay in World.Apply.
func Decode(body []byte, corrProp, replyTo string) (cmd contracts.Command, name contracts.CommandName, reason contracts.ReasonKey, err error) {
	if replyTo == "" {
		return cmd, "", "", errors.New("command: empty reply_to")
	}
	if !uuidRE.MatchString(corrProp) {
		return cmd, "", "", fmt.Errorf("command: correlation_id property %q is not a UUID", corrProp)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return cmd, "", "", fmt.Errorf("command: body is not a JSON object: %v", err)
	}
	var raw string
	if err := json.Unmarshal(obj["command"], &raw); err != nil {
		return cmd, "", "", errors.New("command: missing or non-string command name")
	}
	name = contracts.CommandName(raw)
	spec, ok := fields[name]
	if !ok {
		return cmd, "", "", fmt.Errorf("command: unknown command %q", raw)
	}
	if !valid(obj, corrProp, spec) {
		return cmd, name, contracts.ReasonKeyInvalidRequest, nil
	}
	if err := cmd.UnmarshalJSON(body); err != nil {
		return contracts.Command{}, name, contracts.ReasonKeyInvalidRequest, nil
	}
	if _, err := cmd.ValueByDiscriminator(); err != nil {
		return contracts.Command{}, name, contracts.ReasonKeyInvalidRequest, nil
	}
	return cmd, name, "", nil
}

func valid(obj map[string]json.RawMessage, corrProp string, spec map[string]kind) bool {
	for k := range obj {
		if _, ok := spec[k]; !ok && k != "command" && k != "correlation_id" {
			return false
		}
	}
	var id string
	if json.Unmarshal(obj["correlation_id"], &id) != nil || !uuidRE.MatchString(id) || !strings.EqualFold(id, corrProp) {
		return false
	}
	for field, k := range spec {
		r, ok := obj[field]
		if !ok || !checkKind(r, k) {
			return false
		}
	}
	if r, ok := obj["incident"]; ok {
		return validIncident(r)
	}
	return true
}

func checkKind(r json.RawMessage, k kind) bool {
	switch k {
	case kString:
		var s string
		return json.Unmarshal(r, &s) == nil
	case kInteger:
		_, ok := integer(r)
		return ok
	case kSeed:
		n, ok := integer(r)
		return ok && n >= 0
	case kObject:
		var m map[string]json.RawMessage
		return json.Unmarshal(r, &m) == nil && m != nil
	case kDayType:
		var s string
		return json.Unmarshal(r, &s) == nil && (s == string(contracts.Weekday) || s == string(contracts.WeekendHoliday))
	case kJumpTime:
		var s string
		return json.Unmarshal(r, &s) == nil && jumpTimeRE.MatchString(s)
	}
	return false
}

func integer(r json.RawMessage) (int64, bool) {
	var n json.Number
	if len(r) == 0 || r[0] == '"' || json.Unmarshal(r, &n) != nil {
		return 0, false
	}
	if i, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
		return i, true
	}
	f, err := n.Float64()
	if err != nil || f != math.Trunc(f) || math.Abs(f) >= 1<<62 {
		return 0, false
	}
	return int64(f), true
}

func validIncident(r json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(r, &m) != nil {
		return false
	}
	var typ string
	if json.Unmarshal(m["type"], &typ) != nil {
		return false
	}
	var required map[string]kind
	var optional string
	switch typ {
	case "facility_out_of_service":
		required = map[string]kind{"facility_id": kString}
	case "train_delay":
		required = map[string]kind{"delay_minutes": kInteger}
		optional = "train_id"
	default:
		return false
	}
	for k := range m {
		if _, ok := required[k]; !ok && k != "type" && k != optional {
			return false
		}
	}
	for field, k := range required {
		v, ok := m[field]
		if !ok || !checkKind(v, k) {
			return false
		}
	}
	if v, ok := m[optional]; ok && optional != "" && !checkKind(v, kString) {
		return false
	}
	return true
}
