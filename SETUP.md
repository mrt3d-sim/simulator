# Setup (simulator, MacBook from zero)

Concept/demo — not an official MRT Jakarta product; data simulated.

Full-stack setup: [../platform/docs/SETUP-MACBOOK.md](../platform/docs/SETUP-MACBOOK.md). This file covers
this repo alone. Any sibling folder works; `~/code/mrt3d-sim/` is the recommended default.

1. Install Homebrew, then `brew install go gh git`.
2. Clone siblings: `platform` and `simulator` into the same parent folder.
3. `cd simulator && cp .env.example .env` (names only; fill values locally, never commit `.env`).
4. Planned, Phase 1: `go test ./...`, then `go run ./cmd/simulator --stdout` (no RabbitMQ needed).
5. With the full stack, RabbitMQ is started by `make up` in platform.

Currently there is no product code, so steps 4 and 5 do not work yet.
