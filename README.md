# simulator

Headless Go simulator for the MRT Jakarta 3D station demo (Bundaran HI Bank Jakarta terminus). It
advances a seeded world in 1 simulated-second ticks (1x to 60x), publishes delta and snapshot events
to RabbitMQ, and answers control commands (speed, pause, jump, day type, incidents).

> Concept/demo — not an official MRT Jakarta product; data simulated.

Status: skeleton only, no product code yet (Phase 1 builds it).

## Why

The simulator is the single owner of live state, so the 3D viewer and the 2D dashboard agree by
construction. See ADR 0002 and ADR 0005 in the platform repo.

## Runs alone

`simulator --stdout` (planned) prints events as NDJSON with no RabbitMQ; record mode writes the shared
mock fixture.

## Links

- Requirements: [PRD](../platform/docs/PRD.md) (SIM-01 to SIM-29)
- [Architecture](../platform/docs/ARCHITECTURE.md)
- Contracts: `../platform/contracts` (AsyncAPI)
- Setup: [SETUP.md](SETUP.md), [CLAUDE.md](CLAUDE.md)
