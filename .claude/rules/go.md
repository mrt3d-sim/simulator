# Go rules

- Standard library first; no web framework. Any third-party dependency needs a one-line reason in the PR.
- Layout: `cmd/simulator` entrypoint, `internal/*` packages (clock, timetable, world, publish).
- `gofmt` and `go vet` clean; errors wrapped with `%w`, never ignored.
- Simulation core is pure and deterministic: no `time.Now` or global `rand` inside it; inject a clock
  and a seeded `rand.Rand`.
- Table-driven tests; test the PRD acceptance check of each SIM requirement, named by ID.
- Config comes from flags and environment variable names listed in `.env.example`.
- Assumptions (dwell, capacity, thresholds) live in config with an `assumption` note.
