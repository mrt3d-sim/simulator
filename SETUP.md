# Setup (simulator, MacBook from zero)

Concept/demo — not an official MRT Jakarta product. All operational data is simulated.

No access to `platform`? The README's Run it steps are enough.

Full-stack setup: `docs/SETUP-MACBOOK.md` in the private companion repo `platform` (members only). This file covers this repo alone.

1. Install Homebrew, then `brew install go gh git` (Go 1.27 or newer, see `go.mod`).
2. Clone: `mkdir -p ~/code/mrt3d-sim && cd ~/code/mrt3d-sim && gh repo clone mrt3d-sim/simulator`.
   Optional, members only: `gh repo clone mrt3d-sim/platform` next to it.
3. `.env.example` lists the environment variable names. Nothing loads a `.env` file: export the
   variables you need in your shell (never commit values).
4. `go test ./...` runs the unit tests; without `../platform` the contract tests are skipped.
5. `go run ./cmd/simulator --stdout` prints NDJSON events in real time (WIB); no RabbitMQ needed. Between the
   last train and 05:00 the station is closed; use `--start 07:00:00` for a simulated run. Add `--fast --until 07:10:00 --start 07:00:00` for a short run.
6. With RabbitMQ (members only, uses `platform`): `docker compose up -d --wait rabbitmq` in `../platform`, set the broker URL env variable
   in your shell, run `go run ./cmd/simulator`; `go test -tags integration ./...` runs the broker tests.
7. Docker image: `docker build -t mrt3d-simulator .` (needs Docker Desktop).

Never commit credentials. Members: run `bash ../platform/scripts/check-secrets.sh .` before every commit.
