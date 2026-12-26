// Package engine drives a world on a wall clock: tick rate from the multiplier, pause, snapshot
// cadence, commands between ticks and authored command scripts. Only the Run goroutine touches
// the world.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/world"
)

// DefaultSnapshotEvery is the snapshot cadence when Options.SnapshotEvery is zero (SIM-21).
const DefaultSnapshotEvery = 5 * time.Second

// maxCatchUp is the most overdue ticks run back to back on one wake-up. A loop further behind
// (slow sink, stalled process) drops the backlog and re-bases the tick deadline at now, so a
// stall never turns into a burst of simulated time. In real time the world resyncs instead.
const maxCatchUp = 5

// Event kinds passed to Sink.Publish.
const (
	KindSnapshot = "snapshot"
	KindDelta    = "delta"
)

// ErrNotRunning is returned by Submit when Run has not started or has returned.
var ErrNotRunning = errors.New("engine: not running")

// Sink receives every event as JSON. Publish errors are logged and never stop the loop.
type Sink interface {
	Publish(kind string, body []byte) error
}

// Options configures an engine.
type Options struct {
	// SnapshotEvery is the snapshot cadence on the engine clock, also while paused; 0 means
	// DefaultSnapshotEvery.
	SnapshotEvery time.Duration
	// Until stops Run after the tick whose sim_time reaches it (that delta, then a final
	// snapshot); 0 means no limit.
	Until simtime.T
	// Script entries are applied in order when the simulated time reaches At.
	Script []ScriptEntry
	// Fast makes Run return once the world is paused (end of day), after a final snapshot.
	Fast bool
	// NoHistory leaves the last 110 minutes out of the snapshots (SIM-31), for --record and --stdout:
	// their readers would load them with every one. No layer says so when the api does not get them.
	NoHistory bool
	// Logger receives accepted commands, sink errors and catch-up drops; nil discards.
	Logger *slog.Logger
}

// Engine runs one world. Create with New, start with Run, send commands with Submit.
type Engine struct {
	w    *world.World
	clk  Clock
	sink Sink
	opt  Options
	log  *slog.Logger

	reqs    chan request
	snapReq chan struct{}
	ran     atomic.Bool
	started chan struct{}
	done    chan struct{}

	// Run goroutine state.
	mult     int
	paused   bool
	realtime bool
	tickBase time.Time
	tickN    int64
	nextSnap time.Time
	script   int
	timer    <-chan time.Time
	armedAt  time.Time
}

type request struct {
	ctx   context.Context // for the logs only
	cmd   contracts.Command
	reply chan world.Result
}

// New returns an engine for w. The world must not be used by anyone else once Run starts.
func New(w *world.World, clk Clock, sink Sink, opt Options) *Engine {
	if opt.SnapshotEvery <= 0 {
		opt.SnapshotEvery = DefaultSnapshotEvery
	}
	log := opt.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{
		w: w, clk: clk, sink: sink, opt: opt, log: log,
		reqs:    make(chan request),
		snapReq: make(chan struct{}, 1),
		started: make(chan struct{}),
		done:    make(chan struct{}),
	}
}

// Run publishes the initial snapshot and drives the world until Until, until the world pauses in
// Fast mode, or until ctx is cancelled. Cancellation is a clean shutdown and returns nil. It
// returns an error for an invalid Until or script, or when a script command is rejected.
// Run may be called once.
func (e *Engine) Run(ctx context.Context) error {
	if !e.ran.CompareAndSwap(false, true) {
		return errors.New("engine: Run called twice")
	}
	defer close(e.done)
	if err := e.validate(); err != nil {
		return err
	}

	now := e.clk.Now()
	c := e.w.Clock()
	e.mult, e.paused, e.realtime = c.Multiplier, c.Paused, e.w.Realtime()
	e.rebase(now)
	e.publishSnapshot()
	close(e.started)
	e.nextSnap = now.Add(e.opt.SnapshotEvery)
	if err := e.runScript(); err != nil {
		return err
	}

	for {
		e.arm()
		select {
		case <-ctx.Done():
			return nil
		case <-e.timer:
			e.timer = nil
			stop, err := e.wake()
			if stop || err != nil {
				return err
			}
		case <-e.snapReq:
			e.publishSnapshot()
			e.nextSnap = e.clk.Now().Add(e.opt.SnapshotEvery)
		case req := <-e.reqs:
			res := e.apply(req.ctx, req.cmd)
			if e.opt.Fast && e.paused {
				e.publishSnapshot()
				req.reply <- res
				return nil
			}
			e.arm()
			req.reply <- res
		}
	}
}

// Started returns a channel closed once Run has published its initial snapshot; Submit is
// accepted from then on.
func (e *Engine) Started() <-chan struct{} { return e.started }

// RequestSnapshot asks Run to publish a snapshot of the current state on its next wake-up,
// without stepping the world; the snapshot cadence restarts from it. It never blocks, requests
// coalesce, and a request made before Run starts is served right after the initial snapshot.
func (e *Engine) RequestSnapshot() {
	select {
	case e.snapReq <- struct{}{}:
	default:
	}
}

// Submit applies cmd between ticks and returns its result. An accepted command's delta is
// published before Submit returns. It returns ErrNotRunning when Run is not running, and the
// ctx error if ctx ends first (the command may still have been applied).
func (e *Engine) Submit(ctx context.Context, cmd contracts.Command) (world.Result, error) {
	select {
	case <-e.started:
	default:
		return world.Result{}, ErrNotRunning
	}
	req := request{ctx: ctx, cmd: cmd, reply: make(chan world.Result, 1)}
	select {
	case e.reqs <- req:
	case <-e.done:
		return world.Result{}, ErrNotRunning
	case <-ctx.Done():
		return world.Result{}, fmt.Errorf("engine: submit: %w", ctx.Err())
	}
	select {
	case r := <-req.reply:
		return r, nil
	case <-ctx.Done():
		return world.Result{}, fmt.Errorf("engine: waiting for reply: %w", ctx.Err())
	}
}

func (e *Engine) validate() error {
	if _, ok := e.clk.(*VirtualClock); ok && !e.opt.Fast {
		return errors.New("engine: a VirtualClock requires Options.Fast")
	}
	start := e.w.Now()
	if u := e.opt.Until; u != 0 && (!simtime.InJumpRange(u) || u <= start) {
		return fmt.Errorf("engine: until %s not after start %s", u, start)
	}
	for i, s := range e.opt.Script {
		if s.At < start {
			return fmt.Errorf("engine: script entry %d at %s is before start %s", i, s.At, start)
		}
		if i > 0 && s.At < e.opt.Script[i-1].At {
			return fmt.Errorf("engine: script entry %d at %s is out of order", i, s.At)
		}
	}
	return nil
}

func (e *Engine) nextTick() time.Time {
	return e.tickBase.Add(time.Duration(e.tickN+1) * time.Second / time.Duration(e.mult))
}

// rebase restarts the tick deadlines at now. In real time the base is the start of the wall second
// the world shows, so ticks stay on WIB seconds and a slow rebuild is caught up; Truncate also
// strips the monotonic reading, which stops while the host sleeps.
func (e *Engine) rebase(now time.Time) {
	e.tickBase, e.tickN = now, 0
	if e.realtime {
		const day = simtime.DayEnd + 1
		t, _ := simtime.FromWall(now)
		lag := (t - e.w.Now() + day) % day
		e.tickBase = now.Truncate(time.Second).Add(-time.Duration(lag) * time.Second)
	}
}

// resync rebuilds a real-time world at the wall time: over midnight, after a gap longer than
// maxCatchUp ticks (host sleep, stall) and after the wall clock stepped back.
func (e *Engine) resync() {
	from := e.w.Now()
	e.publishDelta(e.w.Resync())
	e.publishSnapshot()
	now := e.clk.Now()
	e.nextSnap = now.Add(e.opt.SnapshotEvery)
	e.rebase(now)
	e.log.Info("real-time resync", "from", from.String(), "sim_time", e.w.Now().String(),
		"day_type", string(e.w.Clock().DayType))
}

// arm makes e.timer fire at the earliest pending deadline, keeping the current timer when that
// deadline has not changed.
func (e *Engine) arm() {
	wake := e.nextSnap
	if !e.paused {
		if t := e.nextTick(); t.Before(wake) {
			wake = t
		}
	}
	if e.timer != nil && wake.Equal(e.armedAt) {
		return
	}
	e.timer = e.clk.After(wake.Sub(e.clk.Now()))
	e.armedAt = wake
}

// wake runs every due tick (then the script entries it reaches), then a due snapshot. It reports
// stop when Run should return.
func (e *Engine) wake() (bool, error) {
	now := e.clk.Now()
	if e.realtime && e.nextTick().Sub(now) > maxCatchUp*time.Second {
		e.resync()
	}
	for n := 0; !e.paused && !e.nextTick().After(now); n++ {
		if e.realtime && (n == maxCatchUp || e.w.Now() == simtime.DayEnd) {
			e.resync()
			break
		}
		if n == maxCatchUp {
			e.log.Warn("engine behind wall clock, dropping backlog", "sim_time", e.w.Now().String())
			e.rebase(now)
			break
		}
		e.tickN++
		e.publishDelta(e.w.Step())
		e.paused = e.w.Clock().Paused
		if err := e.runScript(); err != nil {
			return true, err
		}
		if (e.opt.Until != 0 && e.w.Now() >= e.opt.Until) || (e.opt.Fast && e.paused) {
			e.publishSnapshot()
			return true, nil
		}
	}
	if !e.nextSnap.After(now) {
		e.publishSnapshot()
		e.nextSnap = e.nextSnap.Add(e.opt.SnapshotEvery)
		if !e.nextSnap.After(now) {
			e.nextSnap = now.Add(e.opt.SnapshotEvery)
		}
	}
	return false, nil
}

// runScript applies every script entry due at the current simulated time. A rejected entry is an
// authoring bug and stops the run.
func (e *Engine) runScript() error {
	for ; e.script < len(e.opt.Script) && e.opt.Script[e.script].At <= e.w.Now(); e.script++ {
		s := e.opt.Script[e.script]
		if r := e.apply(context.Background(), s.Command); r.Reject != nil {
			return fmt.Errorf("engine: script entry %d at %s: %s rejected: %s",
				e.script, s.At, r.Reject.Command, r.Reject.Reason)
		}
	}
	return nil
}

// apply runs a command, publishes its delta and re-bases the tick deadline at now when the
// multiplier changed, the world resumed or the command rebuilt the world (jump, reset,
// set_day_type, return_to_realtime from a demo mode), so a slow rebuild never shows up as overdue ticks. A rebuild also publishes a
// snapshot right after its delta and restarts the snapshot cadence: a delta cannot replace
// recent_departures, so consumers resync from that snapshot. ctx is for the logs only.
func (e *Engine) apply(ctx context.Context, cmd contracts.Command) world.Result {
	res := e.w.Apply(cmd)
	if res.Delta != nil {
		e.publishDelta(*res.Delta)
	}
	c := e.w.Clock()
	if res.Ack != nil {
		e.logAccepted(ctx, res.Ack, c)
	}
	wasRealtime := e.realtime
	e.realtime = e.w.Realtime()
	rebuilt := res.Ack != nil && (res.Ack.Command == contracts.CommandNameJump ||
		res.Ack.Command == contracts.CommandNameReset || res.Ack.Command == contracts.CommandNameSetDayType ||
		(res.Ack.Command == contracts.CommandNameReturnToRealtime && !wasRealtime))
	now := e.clk.Now()
	if rebuilt {
		e.publishSnapshot()
		e.nextSnap = now.Add(e.opt.SnapshotEvery)
	}
	if rebuilt || c.Multiplier != e.mult || (e.paused && !c.Paused) {
		e.rebase(now)
	}
	e.mult, e.paused = c.Multiplier, c.Paused
	return res
}

// logAccepted logs an accepted command by name and seq; a reset also logs the new seed, day
// type, sim time and multiplier. Nothing else from the payload is logged.
func (e *Engine) logAccepted(ctx context.Context, ack *contracts.CommandAck, c contracts.Clock) {
	attrs := []any{"command", string(ack.Command)}
	if ack.Seq != nil {
		attrs = append(attrs, "seq", *ack.Seq)
	}
	if ack.Command == contracts.CommandNameReset {
		attrs = append(attrs, "seed", c.Seed, "day_type", string(c.DayType),
			"sim_time", e.w.Now().String(), "multiplier", c.Multiplier)
	}
	e.log.InfoContext(ctx, "command accepted", attrs...)
}

func (e *Engine) publishSnapshot() {
	s := e.w.Snapshot()
	s.EmittedAt = e.clk.Now().UTC()
	if !e.opt.NoHistory {
		s.History = new(e.w.History())
	}
	e.publish(KindSnapshot, s)
}

func (e *Engine) publishDelta(d contracts.Delta) {
	d.EmittedAt = e.clk.Now().UTC()
	e.publish(KindDelta, d)
}

func (e *Engine) publish(kind string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		e.log.Error("marshal event", "kind", kind, "err", err)
		return
	}
	if err := e.sink.Publish(kind, b); err != nil {
		e.log.Warn("publish event", "kind", kind, "err", err)
	}
}
