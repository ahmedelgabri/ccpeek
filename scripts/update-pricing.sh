#!/usr/bin/env bash
# Refresh the built-in pricing snapshot from LiteLLM's cross-provider
# pricing database (docs/v2-plan.md §5.3). Run from the repo root:
#
#   ./scripts/update-pricing.sh
#
# Then commit the regenerated internal/pricing/snapshot.json. The pruning
# and merge rules live in pricing.Build, which `ccpeek pricing update` also
# uses at runtime, so the build and the binary refresh prices the same way.
set -euo pipefail

go run ./internal/pricing/gen internal/pricing/snapshot.json internal/pricing/history.json
