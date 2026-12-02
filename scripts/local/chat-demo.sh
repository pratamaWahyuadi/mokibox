#!/bin/bash
# One-command real E2EE DM demo (buyer -> seller) over the live relay, using
# the marketplace contact grant (no mutual follow). Safe to re-run.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
CA=deploy/local/certs/ca/rootCA.pem
API=https://api.mokibox.my.id
RESOLVE=(--cacert "$CA" --resolve api.mokibox.my.id:443:127.0.0.1)

echo "[1/4] Login test1 (penjual) & test2 (pembeli) ke Zitadel lokal…"
SELLER_TOKEN=$(bash scripts/local/token.sh test1 MokiTest1-A)
BUYER_TOKEN=$(bash scripts/local/token.sh test2 MokiTest2-B)

jqid() { python3 -c "import sys,json;print(json.load(sys.stdin)['data']['id'])"; }
SELLER_ID=$(curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $SELLER_TOKEN" $API/api/users/me | jqid)
BUYER_ID=$(curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $BUYER_TOKEN" $API/api/users/me | jqid)
echo "  seller=$SELLER_ID buyer=$BUYER_ID"

echo "[2/4] Pastikan ada listing + contact grant (idempoten)…"
LID=""
cleanup() {
  # Keep the Shop demo clean: archive the temporary chat-demo listing.
  if [ -n "${LID:-}" ]; then
    curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $BUYER_TOKEN" \
      -X DELETE "$API/api/marketplace/listings/$LID/contact" >/dev/null 2>&1 || true
    curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $SELLER_TOKEN" \
      -X DELETE "$API/api/marketplace/listings/$LID" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT
LID=$(curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $SELLER_TOKEN" -H 'Content-Type: application/json' \
  -X POST $API/api/marketplace/listings \
  -d '{"title":"Demo chat item","description":"item untuk demo chat","category":"electronics","price_idr":100000,"city":"Jakarta","condition":"good"}' | jqid)
echo "  listing=$LID"
curl -s "${RESOLVE[@]}" -H "Authorization: Bearer $BUYER_TOKEN" -X POST "$API/api/marketplace/listings/$LID/contact" >/dev/null
echo "  contact grant OK (buyer boleh DM seller tanpa follow)"

echo "[3/4] Jalankan alur E2EE asli (Olm) di dalam container…"
docker run --rm --network mokibox_backend \
  -e API_BASE=$API \
  -e BUYER_TOKEN="$BUYER_TOKEN" -e SELLER_TOKEN="$SELLER_TOKEN" \
  -e BUYER_ID="$BUYER_ID" -e SELLER_ID="$SELLER_ID" \
  -e SSL_CERT_FILE=/certs/rootCA.pem \
  -v "$ROOT/deploy/local/certs/ca/rootCA.pem:/certs/rootCA.pem:ro" \
  -v "$ROOT:/repo" -w /repo golang:1.26.11-alpine \
  go run ./scripts/local/dmdemo

echo "[4/4] Selesai. Pesan rahasia buyer berhasil didekripsi seller (E2EE asli)."
