#!/usr/bin/env bash
# Runs the backend on http://localhost:8000 for development, in the Go dev container (scripts/go-dev.sh; nothing is
# installed on this machine). Its database is backend/data/budget.db. Start it again after a change to the Go code.
#   scripts/dev-backend.sh          without the AI
#   scripts/dev-backend.sh --ai     reads receipts with the Infomaniak AI (issue #56): the token and product ID come from
#                                   the password store and only live in this process's environment and the container's;
#                                   nothing here prints them
# The settings of .env.example count when they are in the environment. A hub on this machine is reached as
# http://host.docker.internal:<port> (HUB_URL; default port 8086), so it must not listen on 127.0.0.1 only.
set -euo pipefail
set +x
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
case "${1:-}" in
    "") ;;
    --ai)
        INFOMANIAK_AI_TOKEN="$(pass show andreas/infomaniak_ai_api_token | head -n 1)"
        INFOMANIAK_AI_PRODUCT_ID="$(pass show andreas/infomaniak_ai_product_id | head -n 1)"
        export INFOMANIAK_AI_TOKEN INFOMANIAK_AI_PRODUCT_ID ;;
    *) echo "usage: scripts/dev-backend.sh [--ai]" >&2; exit 2 ;;
esac
export HUB_URL="${HUB_URL:-http://host.docker.internal:8086}" HUB_PUBLIC_URL="${HUB_PUBLIC_URL:-http://localhost:8086}"
mkdir -p "$root/backend/data"
# On this machine's 127.0.0.1 only. Variables by name: their values are in no command line
args="--init -p 127.0.0.1:8000:8000 --add-host host.docker.internal:host-gateway"
for name in DATABASE_URL ATTACHMENTS_DIR CORS_ORIGINS DEFAULT_LANGUAGE HUB_URL HUB_PUBLIC_URL HUB_APP_KEY INVENTORY_URL \
    INVENTORY_PUBLIC_URL INFOMANIAK_AI_TOKEN INFOMANIAK_AI_PRODUCT_ID RECEIPT_AI_MODEL RECEIPT_AI_READS_PER_HOUR \
    RECEIPT_AI_FAKE INBOUND_SECRET; do
    [ -z "${!name:-}" ] || args+=" -e $name"
done
GO_DIR=backend GO_DEV_ARGS="$args" exec "$root/scripts/go-dev.sh" go run ./cmd/family-budget serve
