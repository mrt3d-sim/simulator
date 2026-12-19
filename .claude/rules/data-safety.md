# Data safety and contracts

- Message shapes come from `../platform/contracts` (AsyncAPI). Change the contract in platform first.
- Reference data only from public https://www.jakartamrt.co.id and https://bisnis.jakartamrt.co.id; label anything else `assumption`.
- Never use the internal systems, internal hosts or internal DBs; no credentials anywhere.
- Never use the Bundaran HI "Tentang Stasiun" text or its Metromini integration (Lebak Bulus content).
- Disclaimer on every UI (none here; README and SETUP carry it): "Concept/demo — not an official MRT Jakarta product. All operational data is simulated."
- Message shapes in platform contracts; alerts are keys plus parameters, never display sentences.
