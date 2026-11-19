#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
go tool oapi-codegen -config oapi-codegen.yaml "${CONTRACTS_DIR:-../platform/contracts}/openapi.yaml"
