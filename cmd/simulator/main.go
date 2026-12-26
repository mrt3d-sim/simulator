// Command simulator runs the MRT Jakarta Bundaran HI world simulation. Concept/demo — not an
// official MRT Jakarta product. All operational data is simulated.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrt3d-sim/simulator/internal/amqpio"
	"github.com/mrt3d-sim/simulator/internal/config"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/engine"
	"github.com/mrt3d-sim/simulator/internal/health"
	"github.com/mrt3d-sim/simulator/internal/logging"
	"github.com/mrt3d-sim/simulator/internal/ndjson"
	"github.com/mrt3d-sim/simulator/internal/seed"
	"github.com/mrt3d-sim/simulator/internal/simtime"
	"github.com/mrt3d-sim/simulator/internal/world"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

const (
	exitSuccess = 0
	exitFailure = 1
	exitUsage   = 2
)

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return usageError{fmt.Sprintf(format, a...)} }

type options struct {
	seed       int64
	dayType    contracts.DayType
	start      simtime.T
	realtime   bool
	multiplier int
	stdout     bool
	record     string
	fast       bool
	until      simtime.T
	script     string
}

// clockMode follows decision 111: real time unless a start was given; recordings and fast runs
// never read the wall clock.
func (o options) clockMode() contracts.ClockMode {
	switch {
	case o.record != "":
		return contracts.Recording
	case o.realtime:
		return contracts.Realtime
	}
	return contracts.Simulated
}

func (o options) mode() string {
	switch {
	case o.stdout:
		return "stdout"
	case o.record != "":
		return "record"
	}
	return "amqp"
}

func envOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

func parseOptions(args []string, getenv func(string) string, stderr io.Writer) (options, error) {
	fs := flag.NewFlagSet("simulator", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		o       options
		seedS   = fs.String("seed", envOr(getenv, "SIM_SEED", "42"), "random seed (env SIM_SEED)")
		dayS    = fs.String("day-type", envOr(getenv, "SIM_DAY_TYPE", "weekday"), "weekday or weekend_holiday; real time takes it from the date (env SIM_DAY_TYPE)")
		startS  = fs.String("start", getenv("SIM_START_TIME"), "start a simulated run at 05:00:00-23:59:59 (env SIM_START_TIME; default real time, 05:00:00 with --fast or --record)")
		multS   = fs.String("multiplier", envOr(getenv, "SIM_MULTIPLIER", "1"), "speed multiplier 1-60; real time is always 1 (env SIM_MULTIPLIER)")
		untilS  = fs.String("until", "", "stop after this simulated time; only with --fast (default 23:59:59)")
		scriptS = fs.String("script", "", "command script JSON; only with --fast")
		recordS = fs.String("record", "", "write NDJSON events to this file")
		stdoutB = fs.Bool("stdout", false, "write NDJSON events to stdout, no RabbitMQ")
		fastB   = fs.Bool("fast", false, "run on a virtual clock, as fast as possible; needs --stdout or --record")
	)
	err := fs.Parse(args)
	o.stdout, o.record, o.fast, o.script = *stdoutB, *recordS, *fastB, *scriptS
	if err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, usagef("unexpected argument %q", fs.Arg(0))
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	name := func(flagName, envName string) string {
		if !explicit[flagName] && getenv(envName) != "" {
			return fmt.Sprintf("--%s (%s)", flagName, envName)
		}
		return "--" + flagName
	}
	if *startS == "" && !explicit["start"] {
		o.realtime = !*fastB && *recordS == ""
		*startS = simtime.DayStart.String()
	}
	if o.seed, err = strconv.ParseInt(*seedS, 10, 64); err != nil || o.seed < 0 {
		return o, usagef("invalid %s %q: want a non-negative integer", name("seed", "SIM_SEED"), *seedS)
	}
	o.dayType = contracts.DayType(*dayS)
	if !o.dayType.Valid() {
		return o, usagef("invalid %s %q: want weekday or weekend_holiday", name("day-type", "SIM_DAY_TYPE"), *dayS)
	}
	if o.start, err = simtime.Parse(*startS); err != nil || !simtime.InJumpRange(o.start) {
		return o, usagef("invalid %s %q: want HH:MM:SS within %s-%s", name("start", "SIM_START_TIME"), *startS, simtime.DayStart, simtime.DayEnd)
	}
	if o.multiplier, err = strconv.Atoi(*multS); err != nil || o.multiplier < 1 || o.multiplier > 60 {
		return o, usagef("invalid %s %q: want an integer 1-60", name("multiplier", "SIM_MULTIPLIER"), *multS)
	}
	if o.stdout && o.record != "" {
		return o, usagef("--stdout and --record are mutually exclusive")
	}
	if o.fast && !o.stdout && o.record == "" {
		return o, usagef("--fast requires --stdout or --record")
	}
	if *untilS != "" && !o.fast {
		return o, usagef("--until requires --fast")
	}
	if o.script != "" && !o.fast {
		return o, usagef("--script requires --fast")
	}
	if o.fast {
		o.until = simtime.DayEnd
		untilName := "--until (default " + simtime.DayEnd.String() + ")"
		if *untilS != "" {
			if o.until, err = simtime.Parse(*untilS); err != nil || !simtime.InJumpRange(o.until) {
				return o, usagef("invalid --until %q: want HH:MM:SS within %s-%s", *untilS, simtime.DayStart, simtime.DayEnd)
			}
			untilName = "--until " + o.until.String()
		}
		if o.until <= o.start {
			return o, usagef("%s must be after %s %s", untilName, name("start", "SIM_START_TIME"), o.start)
		}
	}
	return o, nil
}

func buildWorld(o options) (*world.World, error) {
	a, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("load assumptions: %w", err)
	}
	tts := map[contracts.DayType][]simtime.T{}
	for _, d := range []contracts.DayType{contracts.Weekday, contracts.WeekendHoliday} {
		if tts[d], err = seed.Timetable(d); err != nil {
			return nil, fmt.Errorf("load timetable %s: %w", d, err)
		}
	}
	fs, err := seed.Facilities()
	if err != nil {
		return nil, fmt.Errorf("load facilities: %w", err)
	}
	p := world.Params{
		Seed: o.seed, DayType: o.dayType, Start: o.start, Multiplier: o.multiplier,
		A: a, Timetables: tts, Facilities: fs, Mode: o.clockMode(),
	}
	if !o.fast && o.record == "" {
		p.WallClock = time.Now
	}
	w, err := world.New(p)
	if err != nil {
		return nil, fmt.Errorf("create world: %w", err)
	}
	return w, nil
}

// startAttrs logs the world as started: real time overrides the configured start, day type and speed.
func startAttrs(o options, w *world.World) []any {
	c := w.Clock()
	return []any{"seed", c.Seed, "day_type", string(c.DayType), "start", w.Now().String(),
		"multiplier", c.Multiplier, "clock", string(o.clockMode()), "mode", o.mode()}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	o, err := parseOptions(args, getenv, stderr)
	// The service logs to stdout; with --stdout that stream carries the events, so logs go to stderr.
	logs := stdout
	if o.stdout || o.record != "" || o.fast {
		logs = stderr
	}
	log := logging.New(logs)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitSuccess
		}
		log.Error("invalid configuration", "err", err)
		return exitUsage
	}
	if o.mode() == "amqp" {
		amqpURL := getenv("AMQP_URL")
		if amqpURL == "" {
			log.Error("AMQP_URL is not set")
			return exitUsage
		}
		if !amqpio.ValidURL(amqpURL) {
			// Fixed text only: a parse error could quote part of the userinfo.
			log.Error("invalid AMQP_URL")
			return exitUsage
		}
		return runAMQP(ctx, o, amqpURL, getenv, log)
	}

	var script []engine.ScriptEntry
	if o.script != "" {
		f, err := os.Open(o.script)
		if err != nil {
			log.Error("open --script failed", "err", err)
			return exitUsage
		}
		script, err = engine.LoadScript(f)
		f.Close()
		if err != nil {
			log.Error("load --script failed", "err", err)
			return exitUsage
		}
	}

	w, err := buildWorld(o)
	if err != nil {
		log.Error("startup failed", "err", err)
		return exitFailure
	}
	var out io.Writer = stdout
	var rec recordFile
	if o.record != "" {
		rec, err = createRecord(o.record)
		if err != nil {
			log.Error("create --record failed", "err", err)
			return exitFailure
		}
		out = rec
	}
	sink := ndjson.New(out)
	if o.stdout && !o.fast {
		sink = ndjson.NewLive(out)
	}
	var clk engine.Clock = engine.RealClock{}
	if o.fast {
		clk = engine.NewVirtualClock(time.Now())
	}
	log.Info("start", startAttrs(o, w)...)
	before := w.History()
	eng := engine.New(w, clk, sink, engine.Options{Until: o.until, Script: script, Fast: o.fast, NoHistory: true, Logger: log})
	runErr := eng.Run(ctx)
	if runErr == nil && o.fast && ctx.Err() != nil && w.Now() < o.until {
		runErr = fmt.Errorf("run interrupted at %s before --until %s", w.Now(), o.until)
	}
	if err := sink.Close(); err != nil {
		runErr = errors.Join(runErr, err)
	}
	if rec != nil {
		if runErr != nil {
			rec.Abort()
		} else if err := rec.Commit(); err != nil {
			runErr = err
		} else {
			runErr = writeHistory(o.record, before)
		}
	}
	if runErr != nil {
		log.Error("run failed", "err", runErr)
		return exitFailure
	}
	return exitSuccess
}

// runAMQP publishes events to the events exchange and answers the command queue until ctx ends.
// amqpURL is never logged: it may carry userinfo.
func runAMQP(ctx context.Context, o options, amqpURL string, getenv func(string) string, log *slog.Logger) int {
	exchange := envOr(getenv, "EVENTS_EXCHANGE", "mrt3d.events")
	queue := envOr(getenv, "COMMAND_QUEUE", "mrt3d.commands")
	healthAddr := envOr(getenv, "HEALTH_ADDR", ":8081")

	w, err := buildWorld(o)
	if err != nil {
		log.Error("startup failed", "err", err)
		return exitFailure
	}
	ln, err := net.Listen("tcp", healthAddr)
	if err != nil {
		log.Error("health listen failed", "addr", healthAddr, "err", err)
		return exitFailure
	}
	srv := &http.Server{Handler: health.Handler(), ReadHeaderTimeout: 5 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError)}
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Serve(ln) }()

	log.Info("start", append(startAttrs(o, w), "exchange", exchange, "queue", queue,
		"health_addr", ln.Addr().String())...)
	conn := amqpio.NewConn(amqpURL, log)
	pub := amqpio.NewPublisher(conn, exchange)
	eng := engine.New(w, engine.RealClock{}, quietSink{pub}, engine.Options{Logger: log})

	runCtx, cancel := context.WithCancel(ctx)
	consumeDone := make(chan error, 1)
	go func() {
		consumeDone <- runConsumer(runCtx, cancel, log, eng.Started(), func(ctx context.Context) error {
			return amqpio.Consume(ctx, conn, queue, eng.Submit)
		})
	}()
	watchDone := make(chan struct{})
	go func() {
		pub.Watch(runCtx, eng.RequestSnapshot)
		close(watchDone)
	}()
	runErr := eng.Run(runCtx)
	cancel()
	if err := <-consumeDone; err != nil {
		runErr = errors.Join(runErr, err)
	}
	<-watchDone
	conn.Close() // first: its close deadline unblocks a publisher stuck in a socket write
	pub.Close()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("health server shutdown: %w", err))
	}
	if err := <-srvDone; err != nil && !errors.Is(err, http.ErrServerClosed) {
		runErr = errors.Join(runErr, fmt.Errorf("health server: %w", err))
	}
	if runErr != nil {
		log.Error("run failed", "err", runErr)
		return exitFailure
	}
	return exitSuccess
}

// runConsumer answers commands once the engine has started. A consumer failure other than the
// engine stopping is logged and cancels the run, so the process exits non-zero.
func runConsumer(ctx context.Context, cancel context.CancelFunc, log *slog.Logger, started <-chan struct{},
	consume func(context.Context) error) error {
	select {
	case <-started:
	case <-ctx.Done():
		return nil
	}
	err := consume(ctx)
	if err == nil || errors.Is(err, engine.ErrNotRunning) {
		return nil
	}
	log.Error("command consumer failed", "err", err)
	cancel()
	return err
}

// quietSink hides publisher drops from the engine: the publisher counts them and logs once per
// outage.
type quietSink struct{ p *amqpio.Publisher }

func (s quietSink) Publish(kind string, body []byte) error {
	err := s.p.Publish(kind, body)
	if err != nil && !errors.Is(err, amqpio.ErrDisconnected) && !errors.Is(err, amqpio.ErrDropped) {
		return err
	}
	return nil
}

// recordFile is the --record output: written to a temp file next to the target and renamed into
// place only after a clean run, so a failed run never truncates an existing fixture.
type recordFile interface {
	io.Writer
	Commit() error
	Abort()
}

type tempFile interface {
	io.Writer
	Name() string
	Sync() error
	Close() error
}

// createTemp is a seam for tests.
var createTemp = func(dir string) (tempFile, error) { return os.CreateTemp(dir, ".record-*.tmp") }

type atomicRecord struct {
	f    tempFile
	path string
}

func createRecord(path string) (recordFile, error) {
	f, err := createTemp(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("create temp file for %s: %w", path, err)
	}
	return &atomicRecord{f: f, path: path}, nil
}

func (r *atomicRecord) Write(p []byte) (int, error) { return r.f.Write(p) }

func (r *atomicRecord) Commit() error {
	err := r.f.Sync()
	if cerr := r.f.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	if err != nil {
		_ = os.Remove(r.f.Name())
		return fmt.Errorf("finish --record file %s: %w", r.path, err)
	}
	if err := os.Chmod(r.f.Name(), 0o644); err != nil {
		_ = os.Remove(r.f.Name())
		return fmt.Errorf("chmod --record file %s: %w", r.path, err)
	}
	if err := os.Rename(r.f.Name(), r.path); err != nil {
		_ = os.Remove(r.f.Name())
		return fmt.Errorf("move --record file into place at %s: %w", r.path, err)
	}
	return nil
}

func (r *atomicRecord) Abort() {
	_ = r.f.Close()
	_ = os.Remove(r.f.Name())
}

// writeHistory puts the time before a recording beside it, as <name>.history.json (SIM-31): in the
// recording itself every reader would load it again with every snapshot.
func writeHistory(record string, h contracts.History) error {
	path := strings.TrimSuffix(record, filepath.Ext(record)) + ".history.json"
	b, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	f, err := createRecord(path)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Abort()
		return fmt.Errorf("write %s: %w", path, err)
	}
	return f.Commit()
}
