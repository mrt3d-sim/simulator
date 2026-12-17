package world

import (
	"encoding/json"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
)

// Result is the outcome of one command: either Ack with the command Delta (Ack.Seq = Delta.Seq),
// or Reject with Delta nil and the world unchanged.
type Result struct {
	Ack    *contracts.CommandAck
	Reject *contracts.CommandReject
	Delta  *contracts.Delta
}

// Apply runs one command between ticks (SIM-02..05, SIM-16..18, SIM-22). An accepted command
// emits its own delta at the next seq with the current sim_time and the clock; a rejected one
// changes nothing (no seq, no rng draw, no counter).
func (w *World) Apply(cmd contracts.Command) Result {
	v, err := cmd.ValueByDiscriminator()
	if err != nil {
		return invalid(cmd)
	}
	switch c := v.(type) {
	case contracts.SetSpeedCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameSetSpeed, "", w.setSpeed(c.Multiplier))
	case contracts.PauseCommand:
		return w.reply(c.CorrelationId, contracts.CommandNamePause, "", w.setPaused(true))
	case contracts.ResumeCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameResume, "", w.setPaused(false))
	case contracts.JumpCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameJump, "", w.jump(c.Time))
	case contracts.SetDayTypeCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameSetDayType, "", w.setDayType(c.DayType))
	case contracts.ResetCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameReset, "", w.reset(c))
	case contracts.ReturnToRealtimeCommand:
		return w.reply(c.CorrelationId, contracts.CommandNameReturnToRealtime, "", w.returnToRealtime())
	case contracts.InjectIncidentCommand:
		id, d, reason := w.inject(c.Incident)
		return w.reply(c.CorrelationId, contracts.CommandNameInjectIncident, id, outcome{d, reason})
	case contracts.ClearIncidentCommand:
		d, reason := w.clearIncident(c.IncidentId)
		return w.reply(c.CorrelationId, contracts.CommandNameClearIncident, "", outcome{d, reason})
	}
	return invalid(cmd)
}

// invalid rejects an undecodable command with invalid_request, keeping its name and
// correlation_id when they parse. Reject.Command is empty when the name itself is unknown; no
// contract-valid reply exists then and the caller drops it.
func invalid(cmd contracts.Command) Result {
	var head struct {
		Command       contracts.CommandName   `json:"command"`
		CorrelationId contracts.CorrelationId `json:"correlation_id"`
	}
	if b, err := cmd.MarshalJSON(); err == nil {
		if err := json.Unmarshal(b, &head); err != nil {
			head.CorrelationId = contracts.CorrelationId{}
		}
	}
	if !head.Command.Valid() {
		head.Command = ""
	}
	return Result{Reject: &contracts.CommandReject{
		CorrelationId: head.CorrelationId, Status: contracts.Reject, Command: head.Command, Reason: contracts.ReasonKeyInvalidRequest,
	}}
}

type outcome struct {
	delta  contracts.Delta
	reason contracts.ReasonKey
}

func rejected(r contracts.ReasonKey) outcome { return outcome{reason: r} }

func (w *World) reply(corr contracts.CorrelationId, name contracts.CommandName, incident string, o outcome) Result {
	if o.reason != "" {
		return Result{Reject: &contracts.CommandReject{
			CorrelationId: corr, Status: contracts.Reject, Command: name, Reason: o.reason,
		}}
	}
	d := o.delta
	seq := d.Seq
	ack := &contracts.CommandAck{CorrelationId: corr, Status: contracts.CommandAckStatusAck, Command: name, Seq: &seq}
	if incident != "" {
		ack.IncidentId = &incident
	}
	return Result{Ack: ack, Delta: &d}
}

func validMultiplier(m int) bool { return m >= minMultiplier && m <= maxMultiplier }

func (w *World) setSpeed(m int) outcome {
	if !validMultiplier(m) {
		return rejected(contracts.ReasonKeySpeedOutOfRange)
	}
	if m > minMultiplier {
		w.leaveRealtime()
	}
	w.clock.Multiplier = m
	return outcome{delta: w.commandDelta()}
}

func (w *World) setPaused(p bool) outcome {
	if p {
		w.leaveRealtime()
	}
	w.clock.Paused = p
	return outcome{delta: w.commandDelta()}
}

func jumpTarget(s contracts.JumpTime) (simtime.T, bool) {
	t, err := simtime.Parse(s)
	return t, err == nil && simtime.InJumpRange(t)
}

// jump rebuilds the world at the target time; paused and multiplier are kept.
func (w *World) jump(s contracts.JumpTime) outcome {
	t, ok := jumpTarget(s)
	if !ok {
		return rejected(contracts.ReasonKeyTimeOutOfRange)
	}
	w.leaveRealtime()
	return outcome{delta: w.rebuildDelta(t)}
}

func (w *World) validDayType(d contracts.DayType) bool {
	return d.Valid() && len(w.p.Timetables[d]) > 0
}

// setDayType rebuilds the world at the current time with the new day type.
func (w *World) setDayType(d contracts.DayType) outcome {
	if !w.validDayType(d) {
		return rejected(contracts.ReasonKeyInvalidRequest)
	}
	w.leaveRealtime()
	w.clock.DayType = d
	return outcome{delta: w.rebuildDelta(w.cur.time)}
}

// reset rebuilds with a new seed, day type and multiplier at the given time and unpauses.
func (w *World) reset(c contracts.ResetCommand) outcome {
	t, ok := jumpTarget(c.Time)
	switch {
	case c.Seed < 0 || !w.validDayType(c.DayType):
		return rejected(contracts.ReasonKeyInvalidRequest)
	case !ok:
		return rejected(contracts.ReasonKeyTimeOutOfRange)
	case !validMultiplier(c.Multiplier):
		return rejected(contracts.ReasonKeySpeedOutOfRange)
	}
	w.leaveRealtime()
	w.clock = contracts.Clock{DayType: c.DayType, Multiplier: c.Multiplier, Seed: c.Seed, Mode: w.clock.Mode}
	return outcome{delta: w.rebuildDelta(t)}
}

// returnToRealtime leaves every demo mode (decision 111): seed kept, incidents and alerts cleared
// by the rebuild. Already in real time it changes nothing.
func (w *World) returnToRealtime() outcome {
	switch {
	case w.p.WallClock == nil:
		return rejected(contracts.ReasonKeyInvalidRequest)
	case w.Realtime():
		return outcome{delta: w.commandDelta()}
	}
	return outcome{delta: w.Resync()}
}

func (w *World) inject(spec contracts.IncidentSpec) (string, contracts.Delta, contracts.ReasonKey) {
	v, err := spec.ValueByDiscriminator()
	if err != nil {
		return "", contracts.Delta{}, contracts.ReasonKeyInvalidRequest
	}
	switch s := v.(type) {
	case contracts.FacilityOutageSpec:
		return w.injectFacilityOutage(s)
	case contracts.TrainDelaySpec:
		return w.injectTrainDelay(s)
	}
	return "", contracts.Delta{}, contracts.ReasonKeyInvalidRequest
}
