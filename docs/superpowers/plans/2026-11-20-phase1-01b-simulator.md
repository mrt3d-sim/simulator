# Phase 1 lane 01b — Simulator core (M1.2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> Concept/demo — not an official MRT Jakarta product; data simulated.

**Goal:** A headless, seeded, deterministic Go simulator of Bundaran HI Bank Jakarta (`BHI`) that emits
contract-valid `snapshot`/`delta` events to stdout, an NDJSON file or RabbitMQ, answers RabbitMQ
commands with `ack`/`reject`, and records the shared PLAT-06 fixture.

**Architecture:** A pure core (`internal/world`) holds the whole station state at a simulated
second and advances it one tick at a time; every tick returns the diff against the previous state as
a contract `Delta`. A wall-clock engine (`internal/engine`) drives the core at 1×–60× with an
injected clock (real or virtual for fast runs), emits snapshots every 5 s of its clock, and
serialises commands between ticks. Sinks (NDJSON writer, AMQP publisher) and the AMQP command
consumer sit at the edge (`internal/ndjson`, `internal/amqpio`); `cmd/simulator` wires them.

**Tech Stack:** Go 1.27 (stdlib, `math/rand/v2` PCG, `log/slog`, `net/http`, `embed`);
`github.com/rabbitmq/amqp091-go` (broker client); oapi-codegen v2.8.2 via `go tool` (+ its
`github.com/oapi-codegen/runtime` for unions); `github.com/santhosh-tekuri/jsonschema/v6` and
`go.yaml.in/yaml/v3` (or `gopkg.in/yaml.v3`) for contract validation (SIM-26). Every version exact
in `go.mod`.

**Spec:** `../platform/docs/PRD.md` (M1.2, SIM table, NFRs, Demo script), design spec
`../platform/docs/superpowers/specs/2026-11-19-mrt-3d-sim-design.md` §6, contracts
`../platform/contracts/{asyncapi,openapi}.yaml` + `README.md`, owner decisions in
`../platform/docs/PROGRESS.md`, lane prompt `../platform/prompts/01b-simulator.md`.

## Global Constraints

- Module path `github.com/mrt3d-sim/simulator`; `go 1.27` in `go.mod`.
- Layout: `cmd/simulator`, `cmd/validate`, `internal/*`. Standard library first; each third-party
  dependency gets a one-line reason in its commit body.
- Core is pure and deterministic: no `time.Now`, no global `rand` in `internal/world`,
  `internal/timetable`, `internal/simtime`; one `rand.New(rand.NewPCG(seed, 0x4d5254))` per world.
- `gofmt -l .` empty, `go vet ./...` clean, errors wrapped with `%w`, never ignored.
- Table-driven tests; each PRD acceptance check is a test named `TestSIMnn_…` / `TestNFRnn_…` /
  `TestPLAT06_…`.
- Contract-first: payloads are the generated types from `../platform/contracts/openapi.yaml`
  (oapi-codegen `v2.8.2`, `output-options.skip-prune: true`); never hand-write a payload struct.
  Never edit `../platform`; contract problems go into the handoff block.
- Stream rules: `seq` starts at 0 (initial snapshot), first delta is `seq` 1, never decreases,
  including across `jump` and `reset`; a snapshot's `seq` = last delta's `seq`; delta items fully
  replace stored items; alerts/incidents with `cleared_at` leave the active set.
- Alerts are keys + string params + severity, never sentences (SIM-19).
- AMQP: exchange `mrt3d.events` (topic, durable), routing key `snapshot` / `delta`; queue
  `mrt3d.commands` (durable); reply to default exchange with routing key = `reply_to`, same
  `correlation_id` property; content type `application/json`.
- Env names only (`.env.example`): `AMQP_URL`, `EVENTS_EXCHANGE` (default `mrt3d.events`),
  `COMMAND_QUEUE` (default `mrt3d.commands`), `SIM_SEED` (default 42), `SIM_DAY_TYPE` (default
  `weekday`), `SIM_START_TIME` (default `05:00:00`), `SIM_MULTIPLIER` (default 1), `HEALTH_ADDR`
  (default `:8081`), `CONTRACTS_DIR` (tests/validate; default `../platform/contracts`). Never log
  `AMQP_URL` (it can carry userinfo).
- Every `assumption` value lives in `internal/config/assumptions.json` as `{"value": …, "source":
  "…"}`; `source` is an `https://` URL, starts with `assumption`, or starts with `PRD ` (owner-accepted
  `proposed` thresholds). Seed files carry a source per row.
- Never use the Bundaran HI "Tentang Stasiun" text or Metromini integration.
- Before every commit: `bash ../platform/scripts/check-secrets.sh .` exits 0. Conventional Commits
  (`feat(sim):`, `test(sim):`, `fix(sim):`, `chore:`, `docs:`), subject < 72 chars, no co-author
  line, `git push` to `main` after each commit.
- README and SETUP keep the disclaimer "Concept/demo — not an official MRT Jakarta product; data
  simulated."

## Interpretations (decided here, recorded in the handoff)

- **"departed event" (SIM-06/07):** the `Departure` record in `delta.departures` emitted on the tick
  the train enters `departing`, with `actual` = departure time (matches the contract example
  `trainDeparts`). The `departed` train state follows `DepartedAfterS` later; the next tick removes
  the train via `trains_removed`.
- **"arrival" (SIM-07):** the tick the train enters `doors_open` = departure − dwell.
- **Jump (SIM-04):** rebuilds the world for the target time (fresh world at 05:00:00, same seed and
  day type, stepped silently to the target); active incidents and alerts end (emitted with
  `cleared_at`), paused flag and multiplier kept. `reset` = new seed/day type/multiplier + jump +
  unpause.
- **Commands take effect immediately**, between ticks: an accepted command produces its own delta
  (next `seq`, `sim_time` unchanged, always carrying `clock`); the ack's `seq` is that delta's.
- **End of day:** the tick that would pass 23:59:59 does not advance; the world auto-pauses at
  23:59:59 (delta carries `clock.paused=true`).
- **Unknown/unparseable command name:** `CommandReject.command` is required and enum-bound, so no
  valid reply exists; the consumer logs and drops it (contract gap → handoff).
- **Gate arrays:** 2 (`GATE-1`, `GATE-2`), `assumption` (photo-based; owner site check pending,
  PROGRESS item 4) — handoff notes api/assets must use the same registry.

## Review Focus

1. **Required arrays as `null`.** Snapshot at 05:00:00 has no trains/alerts/incidents/departures; it
   must serialise `[]`, never `null`, or every consumer's schema check fails. → Task 4.
2. **Credentials in logs.** `AMQP_URL` may carry URL userinfo; startup logs, dial errors and
   reconnect logs must never print it. → Task 10.
3. **Delay longer than the same-track gap** (e.g. 60 min at peak): no two trains may occupy one track,
   no trainset may be live twice, departures per track stay in order. → Task 6.
4. **Malformed commands:** bad JSON, unknown `command`, missing `reply_to`/`correlation_id`,
   property/payload `correlation_id` mismatch, out-of-range values — no crash, no hang; known command
   → `reject` with the right key; unknown → logged drop. → Tasks 7 and 10.
5. **Broker restart mid-run:** simulator keeps ticking, drops events while disconnected, reconnects
   with backoff, resumes publishing and consuming without a restart; `seq` continues (api resyncs on
   the gap). → Task 10.

---

## File Structure

| Path | Responsibility |
|---|---|
| `go.mod`, `go.sum` | module, exact pins, `tool` directive for oapi-codegen |
| `oapi-codegen.yaml` | codegen config (package `contracts`, models, skip-prune) |
| `scripts/gen-contracts.sh`, `scripts/check-contracts-drift.sh` | regenerate; fail on diff |
| `internal/contracts/types.go` | generated; never hand-edited |
| `internal/simtime/simtime.go` | `T` seconds-since-midnight, parse/format, day bounds |
| `internal/config/{config.go,assumptions.json}` | embedded assumptions with sources |
| `internal/seed/{seed.go,bundaran-hi-timetable.csv,facilities.json}` | embedded seed data |
| `internal/timetable/timetable.go` | departures → schedule (track, trainset, arrival) |
| `internal/world/*.go` | core: state, step, trains, demand, crowd, facilities, incidents, commands, diff, snapshot |
| `internal/schema/schema.go` | load AsyncAPI → OpenAPI schemas, validate events and replies |
| `internal/engine/{engine.go,clock.go,script.go}` | wall-clock loop, virtual clock, command script |
| `internal/ndjson/ndjson.go` | NDJSON sink (stdout / file) |
| `internal/amqpio/{publisher.go,consumer.go,conn.go}` | AMQP sink, command consumer, reconnect |
| `internal/command/decode.go` | AMQP body + properties → `contracts.Command` or reject reason |
| `internal/health/health.go` | `/healthz` |
| `internal/testenv/testenv.go` | locate `../platform`; skip unless `SIM_REQUIRE_PLATFORM=1` |
| `cmd/simulator/main.go`, `cmd/validate/main.go` | entrypoints |
| `testdata/plat06-script.json` | PLAT-06 / NFR-06 command script |
| `Dockerfile`, `.github/workflows/ci.yml`, `.env.example`, `README.md`, `SETUP.md` | build, CI, docs |

---

### Task 1: Module, contract codegen, drift check, CI

**Files:**
- Create: `go.mod`, `oapi-codegen.yaml`, `scripts/gen-contracts.sh`, `scripts/check-contracts-drift.sh`,
  `internal/contracts/types.go` (generated), `internal/contracts/contracts_test.go`,
  `internal/testenv/testenv.go`
- Modify: `.github/workflows/ci.yml`

**Interfaces:**
- Produces: package `contracts` with `Snapshot`, `Delta`, `Train`, `Platform`, `FacilityState`,
  `Alert`, `AlertSubject`, `Incident`, `Departure`, `Clock`, `Command` (union: `ValueByDiscriminator()`,
  `AsSetSpeedCommand()` …), `IncidentSpec` (union), `CommandAck`, `CommandReject`, `ReasonKey*`,
  `DayType`, `TrainState`, `CrowdLevel`, `Severity`, `AlertKey`, `IncidentType`, `CommandName`
  constants (exact Go names are whatever oapi-codegen emits — later tasks use those).
- Produces: `testenv.PlatformDir(t testing.TB) string` — absolute path of `../platform` found by
  walking up to `go.mod`; `t.Skip` if missing unless env `SIM_REQUIRE_PLATFORM=1` (then `t.Fatal`).
  `testenv.ContractsDir(t)` honours `CONTRACTS_DIR`.

- [ ] **Step 1:** `go mod init github.com/mrt3d-sim/simulator`; set `go 1.27`.
  `go get -tool github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.2`.
- [ ] **Step 2:** `oapi-codegen.yaml` exactly as `../platform/contracts/README.md` "Codegen per
  consumer" (package `contracts`, `models: true`, `output: internal/contracts/types.go`,
  `skip-prune: true`). `scripts/gen-contracts.sh`: `go tool oapi-codegen -config oapi-codegen.yaml
  "${CONTRACTS_DIR:-../platform/contracts}/openapi.yaml"`. `scripts/check-contracts-drift.sh`:
  regenerate, then `git diff --exit-code internal/contracts`.
- [ ] **Step 3: Write failing test** `TestNFR15_GeneratedTypesRoundTrip` in
  `internal/contracts/contracts_test.go`: unmarshal the AsyncAPI example payload
  `bundaranHiMorning` (copy the JSON into the test) into `Snapshot`, marshal back, and assert
  `json` equality (decode both to `map[string]any`, `reflect.DeepEqual`). Also: a `Command` built
  from `{"correlation_id":"8e9f0a1b-2c3d-4e5f-a6b7-c8d9e0f1a2b3","command":"reset","seed":42,"day_type":"weekday","time":"06:55:00","multiplier":1}`
  → `ValueByDiscriminator()` returns `ResetCommand` with `Seed == 42`.
- [ ] **Step 4:** Run `bash scripts/gen-contracts.sh && go test ./internal/contracts/` → PASS
  (fails before generation: package missing). `go mod tidy`.
- [ ] **Step 5:** CI (`.github/workflows/ci.yml`): check out this repo to `simulator/` and
  `mrt3d-sim/platform` to `platform/` (token `${{ secrets.PLATFORM_READ_TOKEN }}`, owner adds a
  read-only fine-grained token — handoff item); `actions/setup-go` with `go-version-file:
  simulator/go.mod`; steps in `simulator/`: `test -z "$(gofmt -l .)"`, `go vet ./...`,
  `bash scripts/check-contracts-drift.sh`, `SIM_REQUIRE_PLATFORM=1 go test ./...`, coverage gate
  (added in Task 11), `bash ../platform/scripts/check-secrets.sh .`.
- [ ] **Step 6:** `go vet ./... && test -z "$(gofmt -l .)"`; check-secrets; commit
  `chore: add Go module and contract codegen` (body: why oapi-codegen + runtime); push.

### Task 2: Sim time, assumptions config, seed data

**Files:**
- Create: `internal/simtime/simtime.go` + `_test.go`; `internal/config/config.go`,
  `internal/config/assumptions.json` + `_test.go`; `internal/seed/seed.go`,
  `internal/seed/bundaran-hi-timetable.csv` (byte copy of
  `../platform/docs/research/data/bundaran-hi-timetable.csv`), `internal/seed/facilities.json` + `_test.go`

**Interfaces:**
- Produces `simtime`: `type T int32` (seconds since 00:00:00); `Parse(s string) (T, error)` (strict
  `HH:MM:SS`, 00–23); `(T) String() string`; `const DayStart T = 18000` (05:00:00), `DayEnd T = 86399`;
  `InJumpRange(t T) bool` (DayStart ≤ t ≤ DayEnd).
- Produces `config`: `type V[T any] struct{ Value T \`json:"value"\`; Source string \`json:"source"\` }`;
  `type Assumptions struct` with fields below; `Load() (Assumptions, error)` (embedded file; validates
  sources and ranges; returns error naming the field).
- Produces `seed`: `Timetable(d contracts.DayType) ([]simtime.T, error)` (sorted, from the embedded
  CSV, `direction == to_lebak_bulus`); `type Facility struct{ ID, Type, Level, LabelID, LabelEN, Source string }`;
  `Facilities() ([]Facility, error)`.

`assumptions.json` fields (Go name → initial value; source text starts `assumption` unless noted):

| Field | Value | Note |
|---|---|---|
| `DwellS` | 240 | turnback dwell, dossier Open question 6; owner decision 3 (4-min default) |
| `ApproachLeadS` | 120 | train appears `approaching` this long before `arriving` |
| `ArrivingS` | 40 | `arriving` → `doors_open` |
| `AlightS` | 60 | `doors_open` → `boarding`; all passengers alight (terminus) |
| `DoorsCloseLeadS` | 30 | `doors_closed` this long before departure |
| `DepartedAfterS` | 30 | `departing` → `departed`; removed one tick later |
| `MinTurnbackS` | 120 | minimum `doors_open` → departure when a held train arrives late |
| `TrackPattern` | [1, 2] | SIM-09, owner decision 3 (alternating, in-platform reversal) |
| `TrainCapacity` | 1950 | six-car Ratangga capacity |
| `BoardRatePaxS` | 20 | boarding passengers per second per train |
| `PlatformCapacity` | 100 | comfort capacity of one platform side's queue zone; calibrated so the weekday AM peak reaches `crowded` as in the PRD Demo script (tune only this value, Task 5) |
| `EgressS` | 90 | seconds an alighting passenger stays on the platform |
| `EgressPenaltyPerOutage` | 0.25 | `EgressS` × (1 + 0.25 × platform ESC/STR out of service) |
| `StopPositionM`, `ApproachStartM`, `ArrivingStartM`, `DepartedM` | 150, 900, 450, 450 | `position_m` geometry |
| `DailyMovements` | {weekday: 13000, weekend_holiday: 8450} | BRD A-05 / dossier Ridership (11,000–15,000; weekend ≈ 65 %) |
| `DailyRange` | {weekday: [11000,15000], weekend_holiday: [6600,10500]} | SIM-12 acceptance range |
| `Curve` | {day type: 76 weights, buckets 05:00…23:45} | weekday: 07:00–09:00 and 17:00–19:00 each 17–18 % of the sum; weekend flatter, midday peak |
| `EntryShare` | {default 0.5, windows: [07:00–09:00 → 0.2, 17:00–19:00 → 0.8]} | dossier Ridership: AM alighting, PM boarding |
| `CrowdBusyAt`, `CrowdCrowdedAbove` | 0.60, 0.85 | source `PRD SIM-13 (proposed, accepted 2026-11-19)` |

`facilities.json`: 20 rows — `ESC-C1…C4` (concourse), `ESC-P1…P4` (platform), `STR-C1…C2`,
`STR-P1…P5`, `LFT-1` (level `concourse`), `GATE-1`, `GATE-2` (concourse), `PSD-1`, `PSD-2`
(platform); labels ID/EN e.g. `{"id":"Eskalator 2, peron","en":"Escalator 2, platform"}`; source:
counts URL `https://www.jakartamrt.co.id/layanan-pelanggan/stasiun/bundaran-hi-bank-jakarta` for ESC/STR/LFT,
`assumption — …` for numbering, gates and PSD.

- [ ] **Step 1: Failing tests:**
  - `TestSimtimeParseFormat`: table `"07:00:00"→25200`, `"23:59:59"→86399`, `"24:00:00"`, `"7:00:00"`,
    `"07:60:00"`, `""` → error; round-trip `String()`.
  - `TestSIM04_JumpRange`: `04:59:59` false, `05:00:00` true, `23:59:59` true.
  - `TestAssumptionsSources`: every `Source` (walk with reflect) is non-empty and has an allowed prefix;
    `Load()` of a copy with an empty source returns an error (test via an internal `parse([]byte)`).
  - `TestSIM12_CurveShape`: weekday curve sum of 07:00–09:00 buckets / total ∈ [0.15, 0.20], same
    for 17:00–19:00; 76 buckets per day type; weekend total / weekday total ∈ [0.60, 0.70].
  - `TestSIM06_SeedCounts`: `Timetable(weekday)` len 142, first `05:06:30`, last `23:31:30`;
    weekend 109, same first/last; strictly increasing.
  - `TestSeedMatchesPlatform`: embedded CSV bytes equal `testenv.PlatformDir(t)` copy.
  - `TestSIM15_Registry`: counts by prefix ESC 8, STR 7, LFT 1, PSD 2, GATE 2; ids match the contract
    `FacilityId` pattern; every row has a source.
- [ ] **Step 2:** `go test ./internal/simtime/ ./internal/config/ ./internal/seed/` → FAIL (undefined).
- [ ] **Step 3:** Implement the three packages (`//go:embed`).
- [ ] **Step 4:** Tests PASS.
- [ ] **Step 5:** check-secrets; commit `feat(sim): add sim time, assumptions and seed data`; push.

### Task 3: Schedule — tracks and trainsets

**Files:** Create `internal/timetable/timetable.go` + `_test.go`

**Interfaces:**
- Consumes: `simtime.T`, `config.Assumptions`.
- Produces: `type Departure struct{ Index int; Time simtime.T; Arrival simtime.T; Track int; Trainset string }`;
  `Build(deps []simtime.T, a config.Assumptions, rng *rand.Rand) []Departure` — `Arrival = Time − DwellS`,
  `Track = TrackPattern[i % len]`, `Trainset = fmt.Sprintf("TS-%02d", (offset+i)%16+1)` with
  `offset = rng.IntN(16)` (first draw of the world rng).

- [ ] **Step 1: Failing tests:** `TestSIM07_ArrivalIsDwellBefore` (every `Arrival == Time-240`);
  `TestSIM09_Alternates` (consecutive tracks differ with `[1,2]`; pattern `[1,1,2]` honoured);
  `TestSIM10_TrainsetIDs` (all match `^TS-(0[1-9]|1[0-6])$`; same seed → equal slices; seeds 1 and 2
  give different offsets for at least one of seeds 1..5).
- [ ] **Step 2–4:** FAIL → implement → PASS.
- [ ] **Step 5:** commit `feat(sim): build schedule with tracks and trainsets`; push.

### Task 4: World core — clock, train state machine, snapshot, diff

**Files:** Create `internal/world/world.go`, `trains.go`, `diff.go`, `snapshot.go`, `world_test.go`,
`trains_test.go`, `helpers_test.go`

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces:
  - `type Params struct{ Seed int64; DayType contracts.DayType; Start simtime.T; Multiplier int; A config.Assumptions; Timetables map[contracts.DayType][]simtime.T; Facilities []seed.Facility }`
  - `New(p Params) (*World, error)` — rejects `Start` outside jump range, multiplier outside 1–60.
    Builds a fresh state at `DayStart`, steps silently to `Start`. `seq` = 0.
  - `(*World) Step() contracts.Delta` — one simulated second (or end-of-day auto-pause, see
    Interpretations); `seq++`; `EmittedAt` left zero (engine fills).
  - `(*World) Snapshot() contracts.Snapshot` — full state, `seq` = current; all required arrays
    non-nil; `recent_departures` last ≤ 10, newest last.
  - `(*World) Now() simtime.T`, `(*World) Clock() contracts.Clock`, `(*World) Seq() int64`.
  - `const StationID = "BHI"`.
- Internal design: `state` value (time, trains keyed by departure index, platforms, facilities,
  active alerts/incidents, recent departures); `Step` computes `next` from `prev`, then
  `diff(prev, next)` produces the delta: changed trains upserted, vanished trains in
  `trains_removed`, changed platforms/facilities upserted, new or changed alerts/incidents upserted,
  ended ones emitted once with `cleared_at`, new departures in `departures`. Floats rounded:
  `load`, `occupancy` 2 dp; `position_m` 1 dp.
- Train lifecycle for departure `d` (times from Task 2 config, `A = d.Arrival`, `D` = expected
  departure incl. delay): `approaching` from `A−ArrivingS−ApproachLeadS`; `arriving` from
  `A−ArrivingS`; `doors_open` at `A`; `boarding` at `A+AlightS`; `doors_closed` at `D−DoorsCloseLeadS`;
  `departing` at `D` (Departure record `{train_id, track, scheduled: d.Time, actual: D}`);
  `departed` at `D+DepartedAfterS`; removed the next tick. `position_m` linear: approaching
  `ApproachStartM→ArrivingStartM`, arriving `→StopPositionM`, departing `StopPositionM→DepartedM`.
  `scheduled_departure` = `d.Time`; `delay_s = D − d.Time`.
- Track gate (SIM-09 invariant): a train may enter `arriving` only when no other train on its track
  is in `arriving`…`departed`; otherwise it stays `approaching` at `ArrivingStartM`; when it enters,
  `doors_open` = entry + `ArrivingS` and `D = max(d.Time + incidentDelay, doorsOpen + MinTurnbackS)`.

- [ ] **Step 1: Failing tests** (helper `newWorld(t, day, start)` uses `config.Load`, `seed.*`, seed 42;
  helper `runUntil(w, t) []contracts.Delta`; helper `transitions(deltas) map[trainKey][]stateAt`
  keyed by trainset + scheduled_departure):
  - `TestSIM01_TicksAdvanceClock`: start 07:00:00, 3,600 `Step()` → `Now() == 08:00:00`; each delta
    `sim_time` increases by 1 s; `seq` 1..3600.
  - `TestSIM06_FullDayDepartures`: weekday from 05:00:00 to 23:59:59 → collected `departures`
    `actual` equal the 142 CSV times in order, `scheduled == actual`; weekend 109.
  - `TestSIM07_ArrivedOneDwellBeforeDeparted`: for every departure, the train's `doors_open`
    transition time == departure − 240 s, same trainset and track.
  - `TestSIM08_StateOrder`: every train shows the 7 states in contract order, times non-decreasing,
    then appears in `trains_removed`.
  - `TestSIM09_NoTrackConflict`: over full weekday and weekend, at every tick at most one train per
    track in `arriving`…`departed`; consecutive arrivals alternate tracks.
  - `TestSIM10_LiveTrainsetUnique`: no trainset id live twice at any tick.
  - `TestSIM04_JumpRebuildsFromTimetable` (via `New` with `Start` 07:00:00, since commands come in
    Task 6): trains present equal exactly the schedule entries whose lifecycle window contains
    07:00:00, with the expected states.
  - `TestSnapshotEmptyArraysNotNull` (Review Focus 1): snapshot at 05:00:00 marshals with
    `"trains":[]`, `"alerts":[]`, `"incidents":[]`, `"recent_departures":[]`, no `null`.
  - `TestDiffReplacesWholeItem`: a train whose state changes is upserted with all required fields.
  - `TestEndOfDayAutoPause`: start 23:59:58, two steps → `Now()==23:59:59`, second delta has
    `clock.paused == true` and `sim_time` 23:59:59; further `Step()` does not advance.
  - `TestDeterministicSameSeed`: two worlds seed 42 full weekday → marshaled deltas byte-equal.
- [ ] **Step 2:** `go test ./internal/world/` → FAIL.
- [ ] **Step 3:** Implement. Platform objects exist for tracks 1 and 2 with `waiting` 0 /
  `occupancy` 0 / `normal` until Task 5; `next_departure` = earliest expected departure on that track
  of a train not yet `departing` (omit if none).
- [ ] **Step 4:** PASS. Full-day tests must run < 2 s (`go test -run SIM06 -v` shows time).
- [ ] **Step 5:** commit `feat(sim): add world core with terminus state machine`; push.

### Task 5: Demand, loads, crowd levels and crowd alerts

**Files:** Create `internal/world/demand.go`, `crowd.go`, `demand_test.go`, `crowd_test.go`; modify
`trains.go`, `world.go`

**Interfaces:**
- Produces: `CrowdLevel(occ float64, a config.Assumptions) contracts.CrowdLevel` (`< 0.60` normal,
  `0.60–0.85` busy inclusive, `> 0.85` crowded).
- Model (all draws from the world rng in a fixed order per tick: entries track 1, track 2, then
  trains by departure index):
  - Entries: per tick, rate `λ = DailyMovements × w_bucket/Σw × entryShare(t) / 900`; sample Poisson
    (Knuth); new passengers join the `waiting` of the track of the next train not yet `doors_closed`.
  - Exits: when a train spawns (`approaching`), `alight = round(Σ exit rate over (prev arrival, this
    arrival] × U(0.85, 1.15))`; arrival `load = min(1, alight/TrainCapacity)`.
  - `doors_open`: alighting spreads evenly over `AlightS` ticks; load falls linearly to 0; each
    alighting cohort stays on the platform `EgressS × (1 + EgressPenaltyPerOutage × outages)` s
    (outages = platform `ESC-P*`/`STR-P*` out of service; 0 until Task 6).
  - `boarding`: board `min(waiting, BoardRatePaxS)` per tick, until doors close or the train is full;
    `load = boarded / TrainCapacity`.
  - Platform: `occupancy = min(1, (waiting + alighters on platform) / PlatformCapacity)`,
    `crowd_level = CrowdLevel(occupancy)`.
  - Crowd alert: on entering `crowded` raise `{id: alr-NNNN, key: alert.platform_crowded,
    params: {track: "1"}, severity: warning, subject: {kind: platform, id: "1"}, raised_at}`; clear
    (`cleared_at`) when `occupancy < 0.85`. Alert counter is per world process, 4 digits.

- [ ] **Step 1: Failing tests:**
  - `TestSIM13_CrowdLevel`: 0.59 normal, 0.60 busy, 0.85 busy, 0.86 crowded.
  - `TestSIM11_LoadOnDoorsOpenAndDeparture`: for every train, load at the first `doors_open` tick <
    load at `arriving`; load at `departed` == boarded count / capacity (track boarded count in a test
    hook `w.boarded(index)` or assert `load ≥ 0` and `≤ 1` plus decreasing/increasing phases).
  - `TestSIM12_WeekdayTotalInRange`: full weekday, entries + alighted ∈ `DailyRange.weekday`;
    weekend ∈ its range.
  - `TestSIM14_CrowdAlertRaiseAndClear`: drive one platform with a test hook
    `w.setWaiting(track, n)`: 86 → one raise; 84 → one clear (same alert id, `cleared_at` set);
    85 does not clear early.
  - `TestDemoScriptAMPeakGetsCrowded`: seed 42 weekday, start 07:15:00 → 07:50:00: at least one
    `alert.platform_crowded` raise and at least one `busy`; 12:00–13:00 has no crowded raise. If this
    fails, tune only `PlatformCapacity` and keep its note.
- [ ] **Step 2–4:** FAIL → implement → PASS; all Task 4 tests still pass.
- [ ] **Step 5:** commit `feat(sim): add demand curve, train load and crowd alerts`; push.

### Task 6: Facilities, incidents and commands in the core

**Files:** Create `internal/world/commands.go`, `incidents.go`, `commands_test.go`,
`incidents_test.go`; modify `world.go`, `demand.go`

**Interfaces:**
- Produces: `type Result struct{ Ack *contracts.CommandAck; Reject *contracts.CommandReject; Delta *contracts.Delta }`;
  `(*World) Apply(cmd contracts.Command) Result` — on ack, `Delta` is the command delta (next `seq`,
  includes `clock`), `Ack.Seq` = its `seq`; on reject, `Delta == nil`, `seq` unchanged.
- Rules (reason keys from `ReasonKey`):
  - `set_speed`: 1–60 else `speed_out_of_range`.
  - `pause` / `resume`: set flag (idempotent ack).
  - `jump`: `InJumpRange` else `time_out_of_range`; rebuild per Interpretations.
  - `set_day_type`: rebuild at current time with the new day type.
  - `reset`: seed, day type, time (`time_out_of_range`), multiplier (`speed_out_of_range`); rebuild
    with new rng, unpause.
  - `inject_incident` `facility_out_of_service`: unknown id → `unknown_facility`; facility already
    out → `incident_already_active`; else incident `inc-NNNN` {type, facility_id, started_at},
    facility `{status: out_of_service, incident_id}`, alert `alert.facility_out_of_service`
    params `{facility_id}`, subject facility, severity warning, `incident_id`. Ack carries `incident_id`.
  - `inject_incident` `train_delay`: target = given `train_id`'s earliest departure not yet
    `departing` (`unknown_train` if none) or, without `train_id`, the earliest departure not yet
    `departing` (`no_upcoming_departure` if none); a target already delayed by an active incident →
    `incident_already_active`. Effect: expected departure `+ delay_minutes×60`; incident
    `{type, train_id, delay_minutes, started_at}`; alert `alert.train_delayed` params
    `{train_id, delay_minutes}`, subject train. When the train departs, the incident and alert
    clear with `cleared_at` = departure time.
  - `clear_incident`: unknown or already-cleared id → `unknown_incident`; facility back to
    `in_service` (no `incident_id`), train delay removed (`D = max(d.Time, now + DoorsCloseLeadS)`
    if past its doors-close point), incident and alert emitted with `cleared_at`.
  - Incident and alert counters never reset (process life), like `seq`.

- [ ] **Step 1: Failing tests** (build commands from JSON via `contracts.Command.UnmarshalJSON`):
  - `TestSIM02_SpeedRange`: 0 and 61 → reject `speed_out_of_range`; 1, 10, 60 → ack, `Clock().Multiplier` set.
  - `TestSIM03_PauseFreezesState`: pause → `Clock().Paused`; snapshot before == snapshot after
    another pause/resume pair with no `Step` (engine-level freeze is tested in Task 8).
  - `TestSIM04_Jump`: run to 08:30, jump 07:00:00 → ack; snapshot trains equal a fresh world started
    at 07:00:00 (same seed); delta has `trains_removed` for every train not live at 07:00; `seq`
    increased; `04:59:59` → `time_out_of_range`.
  - `TestSIM05_DayTypeSwitch`: weekday → `set_day_type weekend_holiday` then run full day → 109
    departures equal weekend CSV (start 05:00:00).
  - `TestSIM15_SnapshotRegistry`: snapshot facilities: ESC 8, STR 7, LFT 1, PSD 2, GATE 2, all `in_service`.
  - `TestSIM16_FacilityOutage`: inject ESC-P2 → ack with `inc-0001`; command delta has facility
    `out_of_service` + `incident_id`, an alert with `params.facility_id == "ESC-P2"`; repeat →
    `incident_already_active`; `ESC-X9` → `unknown_facility`.
  - `TestSIM17_TrainDelay`: inject 3 min (no train id) at 07:00:00 → next `departures` entry has
    `actual − scheduled == 180 s`; that train's `delay_s == 180`; alert `alert.train_delayed`;
    incident cleared at departure. With `train_id` of a far-future trainset → ack on its earliest
    departure; at 23:40 with no upcoming departure → `no_upcoming_departure`.
  - `TestSIM18_Clear`: clear `inc-0001` → facility `in_service`, alert and incident in the delta with
    `cleared_at`; snapshot has no active alert/incident; clear again → `unknown_incident`.
  - `TestSIM19_AlertsAreKeys`: every alert produced in a weekday run with all incident kinds has a
    `key` in the `AlertKey` enum, `params` values ≤ 32 chars without spaces, and the struct has no
    string field other than id/key/params/subject/times (reflect over `contracts.Alert` fields).
  - `TestLongDelayKeepsTracksFree` (Review Focus 3): weekday 07:20, delay 60 min on the next
    departure, run to 09:30: no track conflict, no duplicate live trainset, per-track departure order
    preserved, every train still completes its 7 states.
  - `TestOutageSlowsEgress`: with ESC-P1..P2 out, peak on-platform alighters at 07:30 ≥ the no-outage run.
  - `TestSeqNeverDecreases`: across jump, reset, day type switch.
- [ ] **Step 2–4:** FAIL → implement → PASS; earlier tests pass;
  `go test -cover ./internal/world/` ≥ 70 %.
- [ ] **Step 5:** commit `feat(sim): add facilities, incidents and commands`; push.

### Task 7: Contract validator and command decoding

**Files:** Create `internal/schema/schema.go` + `_test.go`, `cmd/validate/main.go`,
`internal/command/decode.go` + `_test.go`

**Interfaces:**
- Produces `schema`: `Load(contractsDir string) (*Validator, error)` — reads `asyncapi.yaml`, takes
  `components.messages.{snapshot,delta,commandAck,commandReject}.payload.schema.$ref`, compiles the
  referenced `openapi.yaml#/components/schemas/X` (YAML → JSON → `jsonschema.UnmarshalJSON`, whole
  OpenAPI doc added as one resource so internal `$ref`s resolve; `format` assertions on for
  `date-time` and `uuid`). `(*Validator) Event(raw []byte) error` (by `type`),
  `(*Validator) Reply(raw []byte) error` (by `status`).
- Produces `cmd/validate`: `validate [--contracts DIR] FILE.ndjson` → prints
  `FILE: N events (S snapshots, D deltas), 0 violations`, exit 0; on violation prints line number
  and error, exit 1. Also checks: first line is a snapshot; `seq` never decreases.
- Produces `command`: `Decode(body []byte, corrProp, replyTo string) (cmd contracts.Command, name contracts.CommandName, reason contracts.ReasonKey, err error)` —
  `err != nil` means drop (bad JSON, unknown command name, empty `replyTo` or `corrProp`);
  `reason == invalid_request` for a known command whose body fails the `Command` schema in ways
  other than range (types, missing fields, payload/property correlation mismatch); range checks stay
  in `World.Apply`. Decode uses only stdlib + generated types (no schema lib at runtime).

- [ ] **Step 1: Failing tests:**
  - `TestSIM26_ContractExamplesValidate`: every AsyncAPI example payload validates; mutated
    `occupancy: "high"` and an extra `text` field on an alert fail.
  - `TestSIM26_TenMinuteRunValidates`: world seed 42 weekday 07:00 → 600 steps + one of each command
    (ack and reject paths) + snapshots every 5 steps; set `emitted_at` to a fixed time; every event
    and reply passes → 0 violations.
  - `TestSIM19_NoSentenceField`: an alert with a `message` field fails `Event`.
  - `TestDecodeCommands` table (Review Focus 4): `{` → err; `{"command":"explode"}` → err;
    empty reply_to → err; property id ≠ payload id → `invalid_request`; `set_speed` with
    `"multiplier":"ten"` → `invalid_request`; valid `set_speed` 61 → no reason (range left to world).
- [ ] **Step 2–4:** FAIL → implement → PASS (`go get` pinned `santhosh-tekuri/jsonschema/v6` and
  the YAML module; commit body: "contract validation for SIM-26").
- [ ] **Step 5:** commit `feat(sim): validate events against AsyncAPI contract`; push.

### Task 8: Engine — wall clock, multiplier, pause, snapshots, scripts

**Files:** Create `internal/engine/engine.go`, `clock.go`, `script.go`, `engine_test.go`,
`testdata/plat06-script.json`

**Interfaces:**
- Produces:
  - `type Clock interface{ Now() time.Time; After(d time.Duration) <-chan time.Time }`;
    `RealClock{}`; `NewVirtualClock(epoch time.Time) *VirtualClock` (After advances Now by d and
    returns a ready channel); test `FakeClock` with `Advance(d)` in `engine_test.go`.
  - `type Sink interface{ Publish(kind string, body []byte) error }` (`kind` = `snapshot`/`delta`;
    publish errors are logged, never stop the loop).
  - `type ScriptEntry struct{ At simtime.T; Command json.RawMessage }`;
    `LoadScript(r io.Reader) ([]ScriptEntry, error)` (JSON array `[{"at":"07:05:00","command":{…}}]`,
    sorted by `at`; `pause`/`resume` rejected — sim time cannot advance while paused).
  - `type Options struct{ SnapshotEvery time.Duration; Until simtime.T; Script []ScriptEntry; Fast bool }`
  - `New(w *world.World, clk Clock, sink Sink, opt Options) *Engine`;
    `(*Engine) Run(ctx context.Context) error` — returns nil at `Until` (after that tick's delta and a
    final snapshot) or on ctx cancel; `(*Engine) Submit(ctx, cmd contracts.Command) (world.Result, error)`.
- Loop: publish initial snapshot (seq 0 on a fresh world); tick deadlines `last + 1s/multiplier`
  (deadline-based, no drift; a multiplier change re-bases at now); snapshots every `SnapshotEvery`
  of the clock, also while paused; no ticks while paused; commands served immediately between
  ticks; command deltas published before the reply returns; script entries applied when
  `w.Now() == At` (after that tick's delta); `emitted_at = clk.Now().UTC()`. In `Fast` mode with a
  paused world (end of day) `Run` returns.
- `testdata/plat06-script.json`: at `07:05:00` inject `facility_out_of_service` `ESC-P2`
  (correlation `7d6c5b4a-3928-4170-8e6f-5d4c3b2a1908`); at `07:12:00` `clear_incident` `inc-0001`
  (correlation `1a2b3c4d-5e6f-4789-8abc-def012345678`).

- [ ] **Step 1: Failing tests** (FakeClock, in-memory sink):
  - `TestSIM02_SixtyTimes`: multiplier 60, advance fake 60 s in 10 ms steps → 3,600 ticks ± 2 %.
  - `TestSIM02_RealClockShort` (skipped with `-short`): RealClock, 60×, 3 s → 180 ± 4 ticks.
  - `TestSIM03_PauseTenSeconds`: pause via `Submit`, advance 10 s → 0 deltas, 2 snapshots whose
    bodies equal apart from `emitted_at`; resume → next delta `sim_time` = paused time + 1 s.
  - `TestSIM21_SnapshotEvery5s`: at 1× and 60×, snapshot `emitted_at` gaps exactly 5 s (fake) over 30 s.
  - `TestSIM20_DeltaPerTick`: 1×, 10 s → 10 deltas, consecutive `seq`.
  - `TestCommandDuringTickWait`: at 1×, a `Submit` returns its result before the next tick deadline.
  - `TestNFR06_Determinism`: VirtualClock fixed epoch, seed 42 weekday 05:00 → 23:59:59 with the
    plat06 script, twice → output bytes equal; also equal after replacing `emitted_at` with a second
    epoch (proves only wall fields differ).
  - `TestScriptRejectsPause`.
- [ ] **Step 2–4:** FAIL → implement → PASS (`go test -race ./internal/engine/`).
- [ ] **Step 5:** commit `feat(sim): add engine with speed, pause and snapshots`; push.

### Task 9: Standalone binary — stdout, record, seed log, health, Docker

**Files:** Create `cmd/simulator/main.go`, `cmd/simulator/main_test.go`, `internal/ndjson/ndjson.go`
+ `_test.go`, `internal/health/health.go` + `_test.go`, `Dockerfile`, `.dockerignore`; modify
`.env.example` (add `SIM_START_TIME`, `SIM_MULTIPLIER`, `CONTRACTS_DIR` with one-line comments)

**Interfaces:**
- Produces: `ndjson.New(w io.Writer) *Sink` (one JSON object + `\n` per Publish, buffered, `Close()`
  flushes); `health.Handler() http.Handler` (`GET /healthz` → 200 `{"status":"ok"}`).
- `cmd/simulator` flags (env fallback, flag wins): `--seed` (`SIM_SEED`, 42), `--day-type`
  (`SIM_DAY_TYPE`, weekday), `--start` (`SIM_START_TIME`, 05:00:00), `--multiplier`
  (`SIM_MULTIPLIER`, 1), `--stdout`, `--record PATH`, `--fast`, `--until HH:MM:SS` (default
  23:59:59 with `--fast`), `--script PATH`. Modes: `--stdout` → NDJSON to stdout; `--record` → NDJSON
  file; neither → AMQP (Task 10). Logs via `slog` JSON to stderr; start line
  `msg=start seed=42 day_type=weekday start=05:00:00 multiplier=1 mode=stdout`. Exit 2 on bad flags.
  Health server only in AMQP mode.

- [ ] **Step 1: Failing tests:**
  - `TestSIM23_SeedLogged`: run `run(args, env, stdout, stderr)` (testable main) with `SIM_SEED=7
    --stdout --fast --start 07:00:00 --until 07:00:10` → stderr has `"seed":7`; `--seed 9` beats env.
  - `TestSIM24_StdoutNoBroker`: same run with `AMQP_URL` unset → 10 deltas + snapshots on stdout,
    each validates with `schema` (skip via testenv if platform missing).
  - `TestSIM25_RecordFile`: `--record $TMP/x.ndjson` → file validates; first line snapshot.
  - `TestBadFlags`: `--multiplier 61`, `--start 04:00:00`, `--day-type sunday` → exit 2, error names flag.
  - `TestHealthz`.
- [ ] **Step 2–4:** FAIL → implement → PASS.
- [ ] **Step 5: Acceptance (stdout determinism):**
  ```bash
  S="$SCRATCH"   # session scratchpad dir, never the repo (*.ndjson is gitignored anyway)
  go run ./cmd/simulator --stdout --fast --seed 42 > "$S/run1.ndjson"
  go run ./cmd/simulator --stdout --fast --seed 42 > "$S/run2.ndjson"
  diff <(sed -E 's/"emitted_at":"[^"]*"//' "$S/run1.ndjson") \
       <(sed -E 's/"emitted_at":"[^"]*"//' "$S/run2.ndjson") && echo SAME
  go run ./cmd/validate "$S/run1.ndjson"
  grep -c '"type":"delta"' "$S/run1.ndjson"
  ```
  Expected: `SAME`; validate reports 0 violations; 68,399 deltas (05:00:00 → 23:59:59, `--until`
  stops on the 23:59:59 tick, no end-of-day pause delta).
- [ ] **Step 6:** `Dockerfile`: `golang:1.27.x-alpine` build (`CGO_ENABLED=0`), runtime
  `alpine:3.x` (busybox `wget`), non-root user, `EXPOSE 8081`, entrypoint `/simulator`; pin both tags
  to exact existing versions (`docker manifest inspect` first). `docker build -t mrt3d-simulator .`
  succeeds.
- [ ] **Step 7:** commit `feat(sim): add stdout and record modes with health endpoint`; push.

### Task 10: RabbitMQ publish and command request–reply

**Files:** Create `internal/amqpio/conn.go`, `publisher.go`, `consumer.go`, `amqpio_test.go`
(unit, fake channel), `integration_test.go` (`//go:build integration`); modify `cmd/simulator/main.go`

**Interfaces:**
- Consumes: `engine.Sink`, `(*Engine).Submit`, `command.Decode`.
- Produces: `amqpio.NewConn(url string, log *slog.Logger) *Conn` — background dial with backoff
  1 s → 10 s, `Channel()` returns current channel or `ErrDisconnected`; `NewPublisher(c *Conn,
  exchange string) *Publisher` (declares topic exchange per contract bindings; `Publish` returns
  `ErrDisconnected` while down, logged once per outage); `Consume(ctx, c *Conn, queue string, submit
  func(context.Context, contracts.Command) (world.Result, error)) error` — declares the durable
  queue, prefetch 1, per delivery: `command.Decode` → drop (Nack no requeue, log without body
  secrets) / reject reply / `submit` → reply; publish reply to `""` exchange, key `reply_to`,
  `CorrelationId` set, then Ack. `redact(url) string` strips userinfo; errors from `amqp.Dial` are
  wrapped through it.
- `main`: AMQP mode needs `AMQP_URL` (exit 2 if empty, message names the variable only).

- [ ] **Step 1: Failing unit tests** (build every userinfo URL at runtime from parts, e.g.
  `"amqp://" + user + ":" + pass + "@h:5672/"`, so check-secrets never sees one in source): `TestRedact` (`amqp://u:p@h:5672/` → `amqp://h:5672/`);
  `TestStartLogHasNoURL` (run main in AMQP mode against an unreachable `amqp://u:secret@127.0.0.1:1/`,
  cancel after 200 ms → stderr has no `secret`, has `reconnecting`) (Review Focus 2);
  `TestConsumerRepliesOncePerCommand` with a fake channel interface (one reply per delivery,
  correlation id copied, malformed → no reply + Nack).
- [ ] **Step 2: Failing integration tests** (`go test -tags integration ./internal/amqpio/`; need
  `make up` in `../platform` and `AMQP_URL` exported in the shell, e.g. to the local broker; skip if
  unset): start the full main in AMQP mode in-process with a temp exchange/queue name;
  - `TestSIM20_OneDeltaPerTick`: bind a temp queue to `delta`, 1×, 5 s → 5 ± 1 deltas, consecutive seq.
  - `TestSIM21_SnapshotsEvery5s`: 1× and 60×, 16 s → gaps 5 s ± 0.5 s (receive time).
  - `TestSIM22_EachCommandOneReply`: send all 8 command types + one reject case with
    `reply_to`/`correlation_id` → exactly one reply each within 2 s, matching correlation id, each
    passes `schema.Reply`.
  - `TestNFR08_ReplyP95`: 100 `set_speed` commands at 1× → p95 reply latency < 1 s.
  - `TestNFR07_InjectVisibleFast`: inject → the command delta (with `out_of_service`) arrives on the
    events exchange < 500 ms after send.
  - `TestBrokerRestart` (Review Focus 5, manual-gated by `SIM_TEST_BROKER_RESTART=1`): `docker restart
    mrt3d-sim-rabbitmq-1` mid-run → deltas resume within 15 s, seq strictly greater, process alive.
- [ ] **Step 3–4:** implement → unit PASS, integration PASS with broker up (`go get` pinned
  `github.com/rabbitmq/amqp091-go`, commit body: "RabbitMQ client, the only runtime dependency").
- [ ] **Step 5:** Manual with stack: `make up` (platform), `AMQP_URL=… go run ./cmd/simulator`,
  `curl -s localhost:8081/healthz` → `{"status":"ok"}`.
- [ ] **Step 6:** commit `feat(sim): publish events and answer commands over RabbitMQ`; push.

### Task 11: PLAT-06 fixture, coverage gate, docs, handoff

**Files:** Create `fixtures` output in `../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson`
(owner-approved Bash write; not committed here); modify `README.md`, `SETUP.md`,
`.github/workflows/ci.yml`, `CLAUDE.md` (Commands no longer "planned")

- [ ] **Step 1: Failing test** `TestPLAT06_FixtureScript` in `cmd/simulator`: record with
  `--seed 42 --day-type weekday --start 06:55:00 --until 07:25:00 --multiplier 1 --fast --script
  testdata/plat06-script.json` to a temp file → validates; contains an `ESC-P2` `out_of_service`
  delta with alert, then its clear with `cleared_at`; covers ≥ 15 simulated minutes inside
  07:00–09:00; first line snapshot `seq` 0.
- [ ] **Step 2:** PASS (no new code expected; fix if not).
- [ ] **Step 3: Record and validate the fixture** (ask the owner to approve the write):
  ```bash
  go run ./cmd/simulator --record ../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson \
    --seed 42 --day-type weekday --start 06:55:00 --until 07:25:00 --multiplier 1 --fast \
    --script testdata/plat06-script.json
  go run ./cmd/validate ../platform/contracts/fixtures/bhi-weekday-am-peak.ndjson
  ```
  Expected: `… 0 violations`; keep the output for the handoff.
- [ ] **Step 4: Coverage gate:** `go test -coverprofile=coverage.out ./internal/world/ && go tool
  cover -func=coverage.out | tail -1` ≥ 70.0 %; add the same check to CI (`awk` on the total line).
- [ ] **Step 5: Docs:** README (what, modes, flags, env names, owned SIM IDs, assumptions file,
  fixture command, disclaimer), SETUP (zero to `go test ./...` and `--stdout`; integration tests need
  `make up` + `AMQP_URL` in the shell), `CLAUDE.md` Commands section current.
- [ ] **Step 6: Final verification** (superpowers:verification-before-completion): `gofmt -l .`
  empty, `go vet ./...`, `SIM_REQUIRE_PLATFORM=1 go test ./...` all PASS, integration suite PASS with
  broker, stdout determinism diff `SAME`, fixture validate 0 violations, coverage ≥ 70 %,
  check-secrets 0. Commit `docs: document simulator modes and fixture`; push.
- [ ] **Step 7: Handoff block** (print for the owner; do not commit in `../platform`): PROGRESS entry
  (date, commits, closed SIM-01…SIM-26 + PLAT-06, test/coverage/validate output, fixture path,
  interpretations above, contract gap "no reply possible for unknown command name", owner actions:
  `PLATFORM_READ_TOKEN` CI secret, gate-array count shared with api/assets, `PlatformCapacity`
  calibration note); "Next"; and either `prompts/01b-simulator-continue.md` (if anything open) or,
  if this is the last open M1.x lane, ask the owner who writes `02-demo-hardening.md`.
