# simulator

Go simulator for a 3D simulation of an MRT Jakarta station. Concept/demo — not an official MRT Jakarta product. All operational data is simulated.

## Purpose

Headless world simulation of Bundaran HI: simulated clock, timetable-driven trains, terminus
state machine, platform demand and crowd levels, facilities, incidents, alerts. Publishes events to
RabbitMQ and consumes commands. Single owner of live state (ADR 0005). No UI, no public API.

## Stack

Go, standard library first; no web framework (NFR-16). Health endpoint on port 8081 (stdlib `net/http`).
Third-party libraries: `amqp091-go` (RabbitMQ client), `oapi-codegen/runtime` (generated contract types), `jsonschema` and
`yaml` (check messages against the contract). No others expected.
Docs (private companion repo `platform`, members only): `docs/PRD.md`,
`docs/ARCHITECTURE.md`, ADRs 0002, 0004, 0005, 0006, 0010 (`docs/decisions`).

## Commands

- `go build ./...` build
- `go test ./...` unit tests (`SIM_REQUIRE_PLATFORM=1` fails instead of skipping without `../platform`)
- `go test -tags integration ./...` broker tests; skip without `SIM_TEST_AMQP_URL`, a RabbitMQ of their own, never the local stack (SETUP.md)
- `go test -coverprofile=coverage.out ./internal/world/ && go tool cover -func=coverage.out | tail -1` coverage gate, at least 70 %
- `go vet ./... && gofmt -l .` lint
- `go run ./cmd/simulator --seed 42` run against RabbitMQ, in real time (WIB); `--start HH:MM:SS` for a simulated run
- `go run ./cmd/simulator --stdout` standalone mock mode, NDJSON events to stdout, no RabbitMQ
- `go run ./cmd/simulator --record events.ndjson` record mode
- `go run ./cmd/simulator --record ../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson --seed 42 --day-type weekday --start 06:55:00 --until 07:50:00 --multiplier 1 --fast --script testdata/plat06-script.json` the shared PLAT-06 fixture
- `go run ./cmd/validate FILE` validate an NDJSON file against the contract
- `bash scripts/gen-contracts.sh` / `bash scripts/check-contracts-drift.sh` regenerate / check generated types
- `bash ../platform/scripts/check-secrets.sh .` before every commit

## Contracts

Contract-first (NFR-15): messages are defined in `../platform/contracts` (AsyncAPI, private companion
repo `platform`, members only); never invent a payload here. Every event and command reply must
validate against it (SIM-26). Events: `delta` every tick, `snapshot` every 5 s wall-clock, with
monotonic `seq`. Commands arrive on a RabbitMQ command queue as request-reply (`reply_to` +
`correlation_id`), answered `ack` or `reject` with a reason key.
Alerts carry message key, params, severity, never sentences (SIM-19).

## Clock modes

Real time by default, `clock.mode` `realtime` / `simulated` / `recording` (decision 111); behaviour in
README "Clock modes". Only `return_to_realtime` leaves a demo mode.

## Mock / standalone mode

`--stdout` runs without RabbitMQ (SIM-24); `--record` writes the shared fixture
`platform/contracts/fixtures/` (SIM-25, PLAT-06). Same seed, day type and commands give identical
output (NFR-06).

## Rules

- No credentials in any file, prompt, commit or log; config via environment variable names only.
- No internal MRT hosts or DBs; reference data only from public https://www.jakartamrt.co.id and https://bisnis.jakartamrt.co.id.
- Disclaimer on every UI; this repo has no UI, so README and SETUP carry it.
- Go in `simulator` and `api`; Rust in `cms` and `auth`; neither in frontend repos. One framework: none (stdlib).
- All randomness derives from the logged seed (SIM-23).
- Conventional Commits, one logical change per commit, no `Co-Authored-By`.
- Changes reach `main` by a pull request (owner, 2026-12-24), which replaces "push to `main`" in older rules: one branch per topic; `gh pr create --assignee @me` with what, why, evidence and before/after; an independent reviewer agent comments and its findings are mended; with green CI a merge commit, then the branch is deleted. Small useful PRs, never a force-push; on conflicts merge `main` into the branch.
- Run `bash ../platform/scripts/check-secrets.sh .` before every commit.
- Actions in CI are pinned by commit SHA with a version comment.
- Public repo. CI publishes the image of green `main` to GHCR; the hosted stack is in `platform/deploy` (ADR 0015). `platform` stays a private companion repo (members only).

## Requirements

Phase 1 unless noted. Full text in `docs/PRD.md` in `platform`.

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
- SIM-17 inject train_delay, rejected if any departure would pass 23:59:59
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
- SIM-30 real-time start in WIB by default, `clock.mode`, `return_to_realtime`
- SIM-31 the last 110 minutes with every snapshot (`history`), also after a start, a jump and midnight

NFRs: NFR-05 snapshot cadence, NFR-06 seed determinism, NFR-07 incident propagation, NFR-08 control
responsiveness (reply within budget), NFR-12 data provenance, NFR-13 no credentials, NFR-14 public,
hosted, NFR-15 contract-first, NFR-16 one framework, Go in simulator and api, Rust in cms and auth, NFR-17 standalone
repo with README, NFR-18 CI lint, tests and check-secrets.
