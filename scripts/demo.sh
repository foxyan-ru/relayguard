#!/usr/bin/env bash
# Five-minute demo. Start the gateway first:  make run   (in another terminal)
set -euo pipefail
URL="${URL:-http://localhost:8080}"
KEY="${KEY:-demo-key}"
ADMIN="${ADMIN:-dev-admin-change-me}"

chat() { # chat <task> <max_tokens> <prompt>
  curl -s -D - -o /tmp/rg_body.json -X POST "$URL/v1/chat/completions" \
    -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" -H "X-RelayGuard-Task: $1" \
    -d "{\"model\":\"auto\",\"max_tokens\":$2,\"messages\":[{\"role\":\"user\",\"content\":\"$3\"}]}" \
  | grep -iE '^(HTTP/|x-relayguard-(provider|fallback|retries|cost-usd)|x-request-id)' | tr -d '\r' || true
  head -c 140 /tmp/rg_body.json; echo; echo
}
mode() { curl -s -X POST -H "X-Admin-Key: $ADMIN" "$URL/admin/providers/$1/mode?mode=$2&delay_ms=${3:-0}" >/dev/null; }
step() { printf '\n\033[1m== %s ==\033[0m\n' "$1"; }

for p in mock-cheap mock-fast mock-premium; do mode $p ok; done

step "1. Normal routing (expect provider mock-cheap)"
chat default 100 "Summarise: sales grew and churn fell"

step "2. Provider failure: mock-cheap returns 500 (expect fallback=true, then breaker opens)"
mode mock-cheap error500
for i in 1 2 3 4; do chat default 100 "Summarise: request $i"; done
echo "Provider health:"; curl -s -H "X-Admin-Key: $ADMIN" "$URL/admin/providers"; echo
mode mock-cheap ok
echo "(provider fixed; waiting 6s for the breaker cooldown, then one probe request closes it)"
sleep 6
chat default 100 "Summarise: recovery probe"

step "3. Slowdown: mock-cheap takes 2s (attempt timeout 1s forces fallback)"
mode mock-cheap slow 2000
chat default 100 "Summarise: slow provider test"
mode mock-cheap ok
echo "(waiting for breaker cooldown)"; sleep 6

step "4a. Cost policy: premium is over budget, request is downgraded to mock-cheap"
chat summarisation 500 "Summarise: quarterly report"
step "4b. Cost policy: huge max_tokens is rejected with an explanation"
chat summarisation 100000 "Summarise: quarterly report"

step "5. Privacy: a prompt containing an email is routed only to the approved provider"
curl -s -D - -o /dev/null -X POST "$URL/v1/chat/completions" -H "Authorization: Bearer $KEY" \
  -d '{"model":"auto","messages":[{"role":"user","content":"Contact jane.doe@example.com about her invoice"}]}' \
  | grep -iE '^x-relayguard-(provider|category)' | tr -d '\r'

step "Ledger (last 3 rows, newest first)"
curl -s -H "X-Admin-Key: $ADMIN" "$URL/admin/ledger?limit=3"; echo
