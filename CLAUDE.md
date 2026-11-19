# simulator

Go simulator for the MRT Jakarta 3D station demo. Concept/demo — not an official MRT Jakarta product; data simulated.

## Purpose

Headless world simulation of Bundaran HI Bank Jakarta: simulated clock, timetable-driven trains, terminus
state machine, platform demand and crowd levels, facilities, incidents, alerts. Publishes events to
RabbitMQ and consumes commands. Single owner of live state (ADR 0005). No UI, no public API.

## Stack

Go, standard library only; no web framework (NFR-16). Health endpoint on port 8081 (stdlib `net/http`).
RabbitMQ client library is the only expected third-party dependency (decide in Phase 1).
Docs: [PRD](../platform/docs/PRD.md), [ARCHITECTURE](../platform/docs/ARCHITECTURE.md),
ADRs [0002](../platform/docs/decisions/0002-server-side-simulation.md),
[0004](../platform/docs/decisions/0004-rabbitmq-command-event-path.md),
[0005](../platform/docs/decisions/0005-snapshot-ownership.md),
[0006](../platform/docs/decisions/0006-sibling-clone-orchestration.md),
[0010](../platform/docs/decisions/0010-contracts-in-platform.md).

## Commands

All planned — Phase 1 (no product code exists yet):

- `go build ./...` build
- `go test ./...` unit tests
- `go vet ./... && gofmt -l .` lint
- `go run ./cmd/simulator --seed 42` run against RabbitMQ
- `go run ./cmd/simulator --stdout` standalone mock mode, NDJSON events to stdout, no RabbitMQ
- `go run ./cmd/simulator --record events.ndjson` record mode, writes the shared fixture
- `bash ../platform/scripts/check-secrets.sh .` before every commit

## Contracts

Contract-first (NFR-15): messages are defined in `../platform/contracts` (AsyncAPI); never invent a
payload here. Every event and command reply must validate against it (SIM-26). Events: `delta` every
tick, `snapshot` every 5 s wall-clock, with monotonic `seq`. Commands arrive on a RabbitMQ command
queue as request-reply (`reply_to` + `correlation_id`), answered `ack` or `reject` with a reason key.
Alerts carry message key, params, severity, never sentences (SIM-19).

## Mock / standalone mode

`--stdout` runs without RabbitMQ (SIM-24); `--record` writes the shared fixture
`platform/contracts/fixtures/` (SIM-25, PLAT-06). Same seed, day type and commands give identical
output (NFR-06).

## Rules

- No credentials in any file, prompt, commit or log; config via environment variable names only.
- No internal MRT hosts or DBs; reference data only from public https://www.jakartamrt.co.id.
- Every UI-facing string carries the disclaimer; this repo has no UI, but docs and logs banners keep it.
- Go lives only here and in `api`; never Go in frontend repos. One framework: none (stdlib).
- All randomness derives from the logged seed (SIM-23).
- Conventional Commits, one logical change per commit, no `Co-Authored-By`.
- Run `bash ../platform/scripts/check-secrets.sh .` before every commit; push to `main`.
- Never create a public repo or deploy.

## Requirements

Phase 1 unless noted. Full text in [PRD](../platform/docs/PRD.md).

- SIM-01 fixed 1 s simulated tick
- SIM-02 runtime multiplier 1x to 60x, out of range rejected
- SIM-03 pause and resume freezes state
- SIM-04 jump to any time 05:00:00 to 23:59:59, rebuild state
- SIM-05 day type weekday / weekend_holiday
- SIM-06 departures follow timetable seed CSV to the second (142 / 109)
- SIM-07 arrival one turnback dwell before each departure
- SIM-08 terminus state machine, event per transition
- SIM-09 alternating tracks 1 and 2 (assumption)
- SIM-10 trainset IDs TS-01 to TS-16, deterministic
- SIM-11 train load 0.00 to 1.00
- SIM-12 platform demand curve per 15 min bucket
- SIM-13 crowd level normal / busy / crowded
- SIM-14 crowded raises warning alert, clears below 85 %
- SIM-15 facility registry from seed data
- SIM-16 inject facility_out_of_service
- SIM-17 inject train_delay
- SIM-18 clear_incident
- SIM-19 alerts are keys, never sentences
- SIM-20 delta event every tick
- SIM-21 snapshot every 5 s wall-clock
- SIM-22 commands via RabbitMQ request-reply, ack or reject
- SIM-23 seed by flag or env, logged
- SIM-24 standalone `--stdout` NDJSON
- SIM-25 record mode fixture
- SIM-26 all events validate against AsyncAPI
- SIM-27 multi-station, Dukuh Atas through station (Phase 2)
- SIM-28 train identity across stations (Phase 2)
- SIM-29 line mode, 13 stations (Phase 3)

NFRs: NFR-04 mid-run join, NFR-05 snapshot cadence, NFR-06 seed determinism, NFR-08 control
responsiveness (reply within budget), NFR-12 data provenance, NFR-13 no credentials, NFR-14 private
only, NFR-15 contract-first, NFR-16 one framework, Go only in simulator and api, NFR-17 standalone
repo with README, NFR-18 CI lint, tests and check-secrets.
