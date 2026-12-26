# simulator

Headless Go simulator for the MRT3D Sim station demo: it runs a seeded, simulated MRT Jakarta station and streams its state as events.

> **Concept/demo — not an official MRT Jakarta product. All operational data is simulated.**

![A train comes in beside the platform; then, seen from the platform, it stops, its doors open and people stand by them; sped up 3x](https://raw.githubusercontent.com/mrt3d-sim/viewer/main/docs/media/train.gif)

*Simulation recording, shown by the 3D viewer and sped up 3x: a train comes in, stops and opens its doors. This program decides when.*

See it live: <https://mrt3d.didapatria.com>. Watching needs no account.

## What it is

MRT3D Sim is a concept demo of a 3D simulation of an MRT Jakarta station (Bundaran HI).
This repo is its engine: a program with no screen that advances the station second by second, following
the public timetable in real Jakarta time (WIB) or as a sped-up demo from any time of day. It moves
trains through the terminus, estimates platform crowding, tracks escalators and lifts, and raises alerts
for incidents. It publishes what happens as `delta` and `snapshot` events and answers control commands
(speed, pause, jump, day type, incidents). The 3D viewer and the 2D dashboard both follow this one state;
see the [MRT3D Sim organisation](https://github.com/mrt3d-sim) for the other repos.

## Run it

Standalone, needs only Go (see `go.mod` for the version); no broker, no other repo:

```bash
git clone https://github.com/mrt3d-sim/simulator.git && cd simulator
go run ./cmd/simulator --stdout                     # live, current WIB time, NDJSON events on stdout
go run ./cmd/simulator --stdout --start 07:00:00 --until 07:05:00 --fast   # 5 simulated minutes, instantly
go run ./cmd/simulator --record events.ndjson --start 07:00:00 --until 07:05:00 --fast   # same, to a file
```

Full stack (simulator, RabbitMQ, PostgreSQL, API, `auth`, `cms`, viewer, dashboard, API docs and landing page): `make up`
in the private companion repo `platform` (members only).

## How it fits

```
simulator  --events-->  RabbitMQ (exchange, routing keys delta / snapshot)  -->  api  -->  viewer / dashboard
simulator  <-commands-  RabbitMQ (command queue, request-reply ack / reject)  <--  api
```

Only the simulator owns live state, so the 3D viewer and the 2D dashboard show the same
thing while both follow it. Each can also play the recording below in the browser instead, and then says so. The simulator has no UI and no public API; only a health endpoint (`/healthz`).
Messages are defined contract-first (AsyncAPI + OpenAPI) in the private companion repo `platform`
(members only), cloned as `../platform` for validation and tests.

## Modes and flags

| Mode | How | Notes |
|---|---|---|
| RabbitMQ | `go run ./cmd/simulator` | needs the broker URL env variable below |
| Stdout | `--stdout` | NDJSON events on stdout, no RabbitMQ (SIM-24) |
| Record | `--record FILE` | NDJSON events written to FILE (SIM-25), and the 110 minutes before them to `<FILE without its ending>.history.json` (SIM-31) |

| Flag | Env | Default | Meaning |
|---|---|---|---|
| `--seed` | `SIM_SEED` | 42 | random seed, logged at start (SIM-23) |
| `--day-type` | `SIM_DAY_TYPE` | weekday | `weekday` or `weekend_holiday`; ignored in real time |
| `--start` | `SIM_START_TIME` | real time | start a simulated run at 05:00:00 to 23:59:59 (05:00:00 with `--fast` or `--record`) |
| `--multiplier` | `SIM_MULTIPLIER` | 1 | speed 1 to 60; ignored in real time |
| `--stdout` | | off | stdout mode, flushed every event (every snapshot with `--fast`); exclusive with `--record` |
| `--record` | | | record mode, file path; written only after a complete run (an interrupted `--fast` run keeps the old file and exits 1) |
| `--fast` | | off | virtual clock, as fast as possible; needs `--stdout` or `--record` |
| `--until` | | 23:59:59 | stop at this simulated time, after `--start`; needs `--fast` |
| `--script` | | | command script JSON; needs `--fast` |

Other environment names (see `.env.example`, names only): `AMQP_URL`, `EVENTS_EXCHANGE`,
`COMMAND_QUEUE`, `HEALTH_ADDR`, `CONTRACTS_DIR`. Nothing loads `.env`; export the variables in your
shell. The broker URL can carry credentials; it is never logged. Logs are JSON
lines on stdout, with `--stdout` or `--record` on stderr. Accepted commands are logged at info with name,
`seq` and, when the caller sent one, `request_id` (a reset also with seed, day type, sim time and
multiplier); no other payload.

## Clock modes

Every `clock` carries `mode`:

- `realtime` (default without `--start`): `sim_time` is the host's current time in WIB (fixed UTC+7,
  whatever the host timezone), 1x, ticks on the wall second, day type from the date (Saturday and Sunday
  `weekend_holiday`). Public holidays use the timetable of their weekday; this is an `assumption` until a
  holiday list exists.
- `simulated`: entered by `--start`, `--fast`, or from real time by `pause`, `jump`, `set_day_type`,
  `reset` or a `set_speed` above 1. Only `return_to_realtime` goes back: current WIB time, 1x, unpaused,
  seed kept, incidents and alerts cleared.
- `recording`: everything written by `--record`, also after script commands. Recordings and `--fast` runs
  never read the wall clock, so they stay deterministic and reject `return_to_realtime`.

Before 05:00:00 and after the last train the station is closed: no trains, no `next_departure`.

Real time continues over midnight into the new day type. The simulator rebuilds the world at the current
time in two cases: at midnight, and when the world is more than 5 s off the wall clock (laptop sleep, stall,
clock change). It sends a delta, then a snapshot; active incidents and alerts end.

## Requirements owned

SIM-01 to SIM-26, SIM-30 and SIM-31 (Phase 1). SIM-27 to SIM-29 (multi-station, train identity, line mode) come in later
phases. Tests are named by ID, for example `TestSIM06_...`.

## Assumptions

Every tunable value lives in `internal/config/assumptions.json` as `{"value": ..., "source": ...}`; the
source is a public URL, an `assumption` note, or a `PRD` reference for owner-accepted proposals.
`PlatformCapacity` is 100, calibrated to the demo script. 10-minute-headway shoulder periods also raise
crowd alerts.

## Interpretations

- "departed": the `Departure` record in the delta on the tick the train enters `departing`; the
  `departed` state follows later, then the train is removed.
- "arrival": the tick the train enters `doors_open` (departure minus dwell).
- Jump rebuilds the world from 05:00:00 with the same seed and day type up to the target time; active
  incidents and alerts end with `cleared_at`; pause state and multiplier are kept.
- End of day: a simulated world auto-pauses at 23:59:59; real time continues into the next day.
- Commands take effect immediately, between ticks, as their own delta; the ack carries that delta's `seq`.
- After a rebuild command (`jump`, `reset`, `set_day_type`, `return_to_realtime` from a demo mode) a snapshot
  with the same `seq` follows at once, and the cadence restarts from it. A delta cannot replace
  `recent_departures`, so consumers resync from that snapshot. The rebuild delta never repeats departures.
- An unknown command name has no valid reply in the contract; it is logged and dropped.
- History (SIM-31): every `snapshot` on RabbitMQ also carries the last 110 simulated minutes, as a client that had
  followed the stream would have counted them: the occupancy of each platform side every 15 s, the stops of the trains
  and the incidents that ended. A rebuild simulates the day from 05:00:00 anyway, so it is complete after a start, a
  jump and a reset. Between midnight and 01:50 it reaches into the evening before: the one the simulator lived through
  or, after a restart in the night, that evening simulated again, without the incidents somebody had set. Events of
  `--stdout` and `--record` do not carry it. It takes 2 to 4 KB and well under a millisecond, every 5 s.

## Fixture (PLAT-06)

The shared fixture lives in the private companion repo `platform` (members only), cloned as
`../platform`. The viewer and the dashboard have a copy and play it as their "peak-hour recording" when somebody asks for it.

```bash
go run ./cmd/simulator --record ../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson \
  --seed 42 --day-type weekday --start 06:55:00 --until 07:50:00 --multiplier 1 --fast \
  --script testdata/plat06-script.json
go run ./cmd/validate ../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson
```

Same seed, day type and commands give identical output (NFR-06). The run to 07:50:00 covers the
ESC-P2 outage (07:05 to 07:12) and crowded platforms with `alert.platform_crowded` raised and cleared.
`bhi-weekday-am-peak.history.json`, written beside it, is what a chart shows of the time before 06:55:00.

## Testing

- Unit: `go test ./...` (contract schemas come from the private companion repo `platform`, members
  only, at `../platform`). With `SIM_REQUIRE_PLATFORM=1` a missing `../platform` fails instead of skipping.
- Integration: `go test -tags integration ./...` with `SIM_TEST_AMQP_URL` set to a RabbitMQ of its own, never the
  local stack ([SETUP.md](SETUP.md)); without it the broker tests skip.
- Coverage gate (CI): at least 70 % on `internal/world`.
- Contract types are generated: `bash scripts/gen-contracts.sh`; `bash scripts/check-contracts-drift.sh`
  fails if the generated file differs. Both need `../platform`.

## Data sources

Public only: the station page on jakartamrt.co.id (timetable), the
[business-site station page](https://bisnis.jakartamrt.co.id/location/details/12) (escalator, stair and lift
counts) and the Wikipedia fleet page (trainset count). Everything else is labelled `assumption`.

## Links

- Setup: [SETUP.md](SETUP.md); contributor rules: [CLAUDE.md](CLAUDE.md)
- Requirements and architecture live in the private companion repo `platform` (members only).

## Licence

Code: MIT ([LICENSE](LICENSE)). Docs and Markdown: CC BY 4.0 ([LICENSE-docs](LICENSE-docs)). Go module
dependencies (see `go.mod`) keep their own licences.

Public repo. The service can be hosted: CI publishes the image of each green commit on `main` as
`ghcr.io/mrt3d-sim/simulator` (linux/amd64, tags `main` and the full commit SHA). A push to `main` takes about 3 minutes in CI
(December 2026). Every push runs all of it, also one that changes only documents.
