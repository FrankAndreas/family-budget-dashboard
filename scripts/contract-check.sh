#!/usr/bin/env bash
# The contract check of the Go backend: both backends run in their own images (the Python one from backend/Dockerfile, so
# Python's version and the packages are the NAS's) and get the same requests; scripts/contract_session.py says what is
# compared and how.
#   scripts/contract-check.sh
# PYTHON: the Python for the driver and the stand-ins, with the backend's packages (default venv/bin/python);
# PY_IMAGE, GO_IMAGE: images to use instead of building them (built ones are removed at the end); ONLY: some of
# session,swapped,views,crossover,deliberate; KEEP: a folder to keep the backends' logs in.
#
# Nothing goes to another server: the hub, the inventory and the AI service are stand-ins on this machine (the AI's
# behind a proxy that refuses every other address), and the containers are in a network of their own that leads nowhere
# but to this machine, with no published port. All data is invented, in a temporary folder that is removed at the end
# with the containers, the network and the images: backend/data is never touched. Needs openssl.
set -euo pipefail

prefix="budget-contract-$$"
# shellcheck source=scripts/proof-setup.sh
source "$(dirname "${BASH_SOURCE[0]}")/proof-setup.sh"

status=0
"${session[@]}" run --gateway "$gateway" --network "$prefix" --prefix "$prefix" --tmp "$tmp" \
    --fake-port "$fake_port" --proxy-port "$proxy_port" --python-image "$py_image" --go-image "$go_image" \
    ${ONLY:+--only "$ONLY"} || status=$?

echo "== What went out, and the logs"
if [ -s "$tmp/fakes/refused.log" ]; then
    echo "a backend asked for another server; the proxy refused it:" >&2
    sort "$tmp/fakes/refused.log" | uniq -c >&2
    status=1
fi
secrets='ai-token-invented|inbound-secret-invented|tok-(Anna|Ben|Lia|Tim|Max|Rudi|Vera)|[a-z]+@example\.ch'
for log in "$tmp/py.log" "$tmp/go.log"; do
    [ -f "$log" ] || continue
    if grep -qE "$secrets" "$log"; then
        echo "A SECRET OR ADDRESS IN $(basename "$log"):" >&2
        grep -E "$secrets" "$log" | head -5 >&2
        status=1
    else
        echo "$(basename "$log"): $(wc -l <"$log") lines, no token, secret or address"
    fi
done
echo "The Go backend's warnings and errors (each once):"
grep -E ' (WARN|ERROR) |level=(WARN|ERROR)' "$tmp/go.log" 2>/dev/null \
    | sed -E 's/^[0-9/ T:.+-]+//; s/^time=[^ ]+ //; s/[0-9a-f]{8}-[0-9a-f-]{27}/<id>/g' \
    | sort | uniq -c | sed 's/^/  /' | cut -c1-260 || true

if [ "$status" = 0 ]; then echo "contract ok"; else echo "contract check failed" >&2; fi
exit "$status"
