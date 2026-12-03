#!/bin/bash
# Print a real Zitadel access token for a local test user (headless login).
# Usage: bash scripts/local/token.sh test1 MokiTest1-A
# Uses the confidential web app (client_secret_basic) + login-client PAT.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
set -a; source "$ROOT/.env"; set +a
CA="$ROOT/deploy/local/certs/ca/rootCA.pem"
AUTH="https://auth.mokibox.my.id"
REDIRECT_URI="https://api.mokibox.my.id/callback"
CLIENT_ID="$ZITADEL_CLIENT_ID"
CLIENT_SECRET="$ZITADEL_CLIENT_SECRET"
USER="${1:-test1}"; PASS="${2:-MokiTest1-A}"
C=(curl -sS --cacert "$CA" --resolve "auth.mokibox.my.id:443:127.0.0.1")
J() { python3 -c "import sys,json;print(json.load(sys.stdin).get('$1',''))"; }

LCPAT=$(docker run --rm -v "${ZITADEL_BOOTSTRAP_VOLUME:-zitadel_zitadel-bootstrap}:/bs" alpine cat /bs/login-client.pat)

loc=$("${C[@]}" -o /dev/null -w '%{redirect_url}' \
  "$AUTH/oauth/v2/authorize?client_id=$CLIENT_ID&response_type=code&scope=openid+profile&redirect_uri=$(printf %s "$REDIRECT_URI" | sed 's|/|%2F|g;s|:|%3A|g')&state=local")
arid=$(printf %s "$loc" | grep -oE 'authRequest=[A-Za-z0-9_]+' | cut -d= -f2)
[ -n "$arid" ] || { echo "no authRequest id (loc=$loc)" >&2; exit 1; }

sresp=$("${C[@]}" -X POST "$AUTH/v2/sessions" -H "Content-Type: application/json" \
  -H "Authorization: Bearer $LCPAT" \
  -d "{\"checks\":{\"user\":{\"loginName\":\"$USER\"},\"password\":{\"password\":\"$PASS\"}}}")
sid=$(printf %s "$sresp" | J sessionId); stok=$(printf %s "$sresp" | J sessionToken)
[ -n "$sid" ] || { echo "session failed: $sresp" >&2; exit 1; }

cb=$("${C[@]}" -X POST "$AUTH/v2/oidc/auth_requests/$arid" -H "Content-Type: application/json" \
  -H "Authorization: Bearer $LCPAT" \
  -d "{\"session\":{\"sessionId\":\"$sid\",\"sessionToken\":\"$stok\"}}")
code=$(printf %s "$cb" | J callbackUrl | grep -oE 'code=[^&]+' | cut -d= -f2)
[ -n "$code" ] || { echo "no code: $cb" >&2; exit 1; }

tres=$("${C[@]}" -X POST "$AUTH/oauth/v2/token" -u "$CLIENT_ID:$CLIENT_SECRET" \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "grant_type=authorization_code" \
  --data-urlencode "code=$code" \
  --data-urlencode "redirect_uri=$REDIRECT_URI")
tok=$(printf %s "$tres" | J access_token)
[ -n "$tok" ] || { echo "token failed: $tres" >&2; exit 1; }
printf %s "$tok"
