# Setup (simulator, MacBook from zero)

Concept/demo — not an official MRT Jakarta product. All operational data is simulated.

No access to `platform`? The README's Run it steps are enough.

Full-stack setup: `docs/SETUP-MACBOOK.md` in the private companion repo `platform` (members only). This file covers this repo alone.

1. Install Homebrew, then `brew install go gh git` (Go 1.27.5 or newer, see `go.mod`).
2. Clone: `mkdir -p ~/code/mrt3d-sim && cd ~/code/mrt3d-sim && git clone https://github.com/mrt3d-sim/simulator`.
   Optional, members only: `gh repo clone mrt3d-sim/platform` next to it.
3. `.env.example` lists the environment variable names. Nothing loads a `.env` file: export the
   variables you need in your shell (never commit values).
4. `go test ./...` runs the unit tests; without `../platform` the contract tests are skipped.
5. `go run ./cmd/simulator --stdout` prints NDJSON events in real time (WIB); no RabbitMQ needed. Between the
   last train and 05:00 the station is closed; use `--start 07:00:00` for a simulated run. Add `--fast --until 07:10:00 --start 07:00:00` for a short run.
6. With RabbitMQ (members only, uses `platform`): `make up` in `../platform`, then `docker compose stop simulator` there. The user is
   `mrt3d_simulator`, its key `SIMULATOR_MQ_KEY` is in `../platform/.env` (never write it into a file here):
   `set -a; . ../platform/.env; set +a; AMQP_URL="amqp://mrt3d_simulator:$SIMULATOR_MQ_KEY@localhost:5672/" go run ./cmd/simulator`.
   The broker tests need a RabbitMQ of their own, never the local stack: `docker run -d --name mrt3d-simulator-testmq -p 127.0.0.1:55674:5672 rabbitmq:4.2.1-management-alpine`,
   then `SIM_TEST_AMQP_URL=amqp://127.0.0.1:55674/ go test -tags integration ./...`. With `SIM_TEST_BROKER_RESTART=<container>`
   they also restart that container.
7. Docker image: `docker build -t mrt3d-simulator .` (needs Docker Desktop).

Never commit credentials. Members: run `bash ../platform/scripts/check-secrets.sh .` before every commit.
