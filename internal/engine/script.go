package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/mrt3d-sim/simulator/internal/command"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// ScriptEntry is one authored command applied when the simulated time reaches At.
type ScriptEntry struct {
	At      simtime.T
	Command contracts.Command
}

// LoadScript reads a JSON array `[{"at":"HH:MM:SS","command":{…}}]` and returns its entries
// sorted by At (stable). Each command must pass the same schema checks as an AMQP command;
// pause and resume are rejected because simulated time cannot advance while paused.
func LoadScript(r io.Reader) ([]ScriptEntry, error) {
	var raw []struct {
		At      string          `json:"at"`
		Command json.RawMessage `json:"command"`
	}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("script: %w", err)
	}
	out := make([]ScriptEntry, 0, len(raw))
	for i, e := range raw {
		at, err := simtime.Parse(e.At)
		if err != nil {
			return nil, fmt.Errorf("script entry %d: %w", i, err)
		}
		if !simtime.InJumpRange(at) {
			return nil, fmt.Errorf("script entry %d: at %s outside %s-%s", i, at, simtime.DayStart, simtime.DayEnd)
		}
		cmd, err := decodeScriptCommand(e.Command)
		if err != nil {
			return nil, fmt.Errorf("script entry %d: %w", i, err)
		}
		out = append(out, ScriptEntry{At: at, Command: cmd})
	}
	slices.SortStableFunc(out, func(a, b ScriptEntry) int { return int(a.At - b.At) })
	return out, nil
}

func decodeScriptCommand(body json.RawMessage) (contracts.Command, error) {
	var head struct {
		CorrelationId string `json:"correlation_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&head); err != nil {
		return contracts.Command{}, fmt.Errorf("command: %w", err)
	}
	cmd, name, reason, err := command.Decode(body, head.CorrelationId, "script")
	switch {
	case err != nil:
		return contracts.Command{}, fmt.Errorf("command: %w", err)
	case reason != "":
		return contracts.Command{}, fmt.Errorf("command %s: %s", name, reason)
	case name == contracts.CommandNamePause || name == contracts.CommandNameResume:
		return contracts.Command{}, fmt.Errorf("command %s not allowed in a script", name)
	}
	return cmd, nil
}
