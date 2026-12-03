#!/bin/bash
# LOCAL Zitadel provisioning for the MokiBox demo (based on the live-verified
# production pattern). Idempotent: search-before-create. Secrets stay in
# ./deploy/local/secrets (gitignored), never /root, never VPS/GitHub.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ZITADEL_DOMAIN="${ZITADEL_DOMAIN:-auth.mokibox.my.id}"
ZITADEL_INTERNAL="${ZITADEL_INTERNAL:-http://127.0.0.1:8081}"
API_BASE="${API_BASE:-https://api.mokibox.my.id}"
CHAT_BASE="${CHAT_BASE:-https://chat.mokibox.my.id}"
H_HOST="Host: $ZITADEL_DOMAIN"
SECDIR="$ROOT/deploy/local/secrets"
mkdir -p "$SECDIR" && chmod 700 "$SECDIR"
IDS="$SECDIR/zitadel-ids.env"
ADMIN_LOGIN="zitadel-admin@zitadel.$ZITADEL_DOMAIN"
ADMIN_PASS="${ADMIN_PASS:-Password1!}"
TMPD=$(mktemp -d); trap 'rm -rf "$TMPD"' EXIT

jqr() { python3 -c "import sys,json;d=json.load(sys.stdin);print(eval(sys.argv[1]))" "$1" 2>/dev/null; return 0; }
LCPAT=$(docker run --rm -v "${ZITADEL_BOOTSTRAP_VOLUME:-zitadel_zitadel-bootstrap}:/bs" alpine cat /bs/login-client.pat)
echo "[1] login-client PAT loaded (${#LCPAT} chars)"

wjson() { printf '%s' "$1" > "$TMPD/body.json"; echo "$TMPD/body.json"; }
SESS=$(curl -s -X POST -H "$H_HOST" -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $LCPAT" \
  -d "{\"checks\":{\"user\":{\"loginName\":\"$ADMIN_LOGIN\"},\"password\":{\"password\":\"$ADMIN_PASS\"}}}" \
  "$ZITADEL_INTERNAL/v2/sessions")
ADMTOK=$(echo "$SESS" | jqr "d['sessionToken']")
if [ -z "${ADMTOK:-}" ] || [ "$ADMTOK" = "None" ]; then
  echo "FATAL: admin session failed:"; echo "$SESS" | head -c 400; echo; exit 1
fi
echo "[2] admin session OK"
AUTH="Authorization: Bearer $ADMTOK"
api() {
  local m=$1 p=$2 data=${3:--}
  if [ "$data" = "-" ]; then
    curl -s -X "$m" -H "$H_HOST" -H "$AUTH" -H 'Content-Type: application/json' "$ZITADEL_INTERNAL$p"
  else
    curl -s -X "$m" -H "$H_HOST" -H "$AUTH" -H 'Content-Type: application/json' -d "@$data" "$ZITADEL_INTERNAL$p"
  fi
}
qname() { printf '{"queries":[{"nameQuery":{"name":"%s","method":"TEXT_QUERY_METHOD_EQUALS"}}]}' "$1"; }

echo "[3] project mokibox"
PROJ_ID=$(api POST /management/v1/projects/_search "$(wjson "$(qname mokibox)")" | jqr "d['result'][0]['id']")
if [ -z "${PROJ_ID:-}" ] || [ "$PROJ_ID" = "None" ]; then
  PROJ_ID=$(api POST /management/v1/projects "$(wjson '{"name":"mokibox"}')" | jqr "d['id']")
fi
[ -n "$PROJ_ID" ] && [ "$PROJ_ID" != "None" ] || { echo "FATAL project"; exit 1; }
echo "PROJECT_ID=$PROJ_ID" > "$IDS"
echo "  project $PROJ_ID"

app_id() { api POST "/management/v1/projects/$PROJ_ID/apps/_search" "$(wjson "$(qname "$1")")" | jqr "d['result'][0]['id']"; }
app_clientid() { api GET "/management/v1/projects/$PROJ_ID/apps/$1" | jqr "d['app']['oidcConfig']['clientId']"; }

echo "[4] mokibox_web (confidential BASIC)"
WEB_ID=$(app_id mokibox_web)
if [ -z "${WEB_ID:-}" ] || [ "$WEB_ID" = "None" ]; then
  WEB=$(api POST "/management/v1/projects/$PROJ_ID/apps/oidc" "$(wjson "{\"name\":\"mokibox_web\",\"redirectUris\":[\"$API_BASE/callback\"],\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":0,\"authMethodType\":0,\"accessTokenType\":1,\"devMode\":false}")")
  WEB_ID=$(echo "$WEB" | jqr "d['appId']"); WEB_CID=$(echo "$WEB" | jqr "d['clientId']"); WEB_SEC=$(echo "$WEB" | jqr "d.get('clientSecret','')")
else
  WEB_CID=$(app_clientid "$WEB_ID")
  # Reuse the existing secret; rotating it would break the running .env.
  WEB_SEC=$(cat "$SECDIR/zitadel-web-client-secret" 2>/dev/null || api POST "/management/v1/projects/$PROJ_ID/apps/$WEB_ID/oidc_config/_generate_client_secret" | jqr "d.get('clientSecret','')")
fi
printf 'WEB_APP_ID=%s\nWEB_CLIENT_ID=%s\n' "$WEB_ID" "$WEB_CID" >> "$IDS"
echo "$WEB_SEC" > "$SECDIR/zitadel-web-client-secret"; chmod 600 "$SECDIR/zitadel-web-client-secret"
echo "  web clientId=$WEB_CID"

echo "[5] mokibox_spa (PKCE public) + Swagger/demo redirects"
SPA_ID=$(app_id mokibox_spa)
SPA_REDIRECTS="[\"$API_BASE/callback\",\"$API_BASE/api/docs/oauth2-redirect.html\",\"$API_BASE/demo/callback\",\"$API_BASE/demo/callback.html\"]"
if [ -z "${SPA_ID:-}" ] || [ "$SPA_ID" = "None" ]; then
  SPA=$(api POST "/management/v1/projects/$PROJ_ID/apps/oidc" "$(wjson "{\"name\":\"mokibox_spa\",\"redirectUris\":$SPA_REDIRECTS,\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":1,\"authMethodType\":2,\"accessTokenType\":1,\"devMode\":false}")")
  SPA_ID=$(echo "$SPA" | jqr "d['appId']"); SPA_CID=$(echo "$SPA" | jqr "d['clientId']")
else
  SPA_CID=$(app_clientid "$SPA_ID")
  api PUT "/management/v1/projects/$PROJ_ID/apps/$SPA_ID/oidc_config" "$(wjson "{\"redirectUris\":$SPA_REDIRECTS,\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":1,\"authMethodType\":2,\"accessTokenType\":1,\"devMode\":false}")" >/dev/null
fi
printf 'SPA_APP_ID=%s\nSPA_CLIENT_ID=%s\n' "$SPA_ID" "$SPA_CID" >> "$IDS"
echo "  spa clientId=$SPA_CID"

echo "[6] mokibox_api (resource server)"
APIA_ID=$(app_id mokibox_api)
if [ -z "${APIA_ID:-}" ] || [ "$APIA_ID" = "None" ]; then
  APIA=$(api POST "/management/v1/projects/$PROJ_ID/apps/api" "$(wjson '{"name":"mokibox_api","authTokenRoleAssertion":true,"accessTokenRoleAssertion":true}')")
  APIA_ID=$(echo "$APIA" | jqr "d['appId']"); APIA_CID=$(echo "$APIA" | jqr "d['clientId']")
else
  APIA_CID=$(api GET "/management/v1/projects/$PROJ_ID/apps/$APIA_ID" | jqr "d['app']['apiConfig']['clientId']")
fi
printf 'API_APP_ID=%s\nAPI_CLIENT_ID=%s\n' "$APIA_ID" "$APIA_CID" >> "$IDS"
echo "  api clientId=$APIA_CID"

echo "[7] mokibox_chat (Tuwunel OIDC, confidential)"
CHAT_ID=$(app_id mokibox_chat)
if [ -z "${CHAT_ID:-}" ] || [ "$CHAT_ID" = "None" ]; then
  # clientId is assigned by Zitadel; callback embeds it, so create then update redirect.
  CHAT=$(api POST "/management/v1/projects/$PROJ_ID/apps/oidc" "$(wjson "{\"name\":\"mokibox_chat\",\"redirectUris\":[\"$CHAT_BASE/_matrix/client/unstable/login/sso/callback/placeholder\"],\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":0,\"authMethodType\":0,\"accessTokenType\":1,\"devMode\":false}")")
  CHAT_ID=$(echo "$CHAT" | jqr "d['appId']"); CHAT_CID=$(echo "$CHAT" | jqr "d['clientId']"); CHAT_SEC=$(echo "$CHAT" | jqr "d.get('clientSecret','')")
  # Set the real callback containing the clientId.
  CUR=$(api GET "/management/v1/projects/$PROJ_ID/apps/$CHAT_ID")
  api PUT "/management/v1/projects/$PROJ_ID/apps/$CHAT_ID/oidc_config" "$(wjson "{\"redirectUris\":[\"$CHAT_BASE/_matrix/client/unstable/login/sso/callback/$CHAT_CID\"],\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":0,\"authMethodType\":0,\"accessTokenType\":1,\"devMode\":false}")" >/dev/null
else
  CHAT_CID=$(app_clientid "$CHAT_ID")
  CHAT_SEC=$(cat "$SECDIR/zitadel-chat-client-secret" 2>/dev/null || api POST "/management/v1/projects/$PROJ_ID/apps/$CHAT_ID/oidc_config/_generate_client_secret" | jqr "d.get('clientSecret','')")
  api PUT "/management/v1/projects/$PROJ_ID/apps/$CHAT_ID/oidc_config" "$(wjson "{\"redirectUris\":[\"$CHAT_BASE/_matrix/client/unstable/login/sso/callback/$CHAT_CID\"],\"grantTypesList\":[0],\"responseTypesList\":[0],\"appType\":0,\"authMethodType\":0,\"accessTokenType\":1,\"devMode\":false}")" >/dev/null
fi
printf 'CHAT_APP_ID=%s\nCHAT_CLIENT_ID=%s\n' "$CHAT_ID" "$CHAT_CID" >> "$IDS"
echo "$CHAT_SEC" > "$SECDIR/zitadel-chat-client-secret"; chmod 600 "$SECDIR/zitadel-chat-client-secret"
echo "  chat clientId=$CHAT_CID"

echo "[8] Actions V2 target + user.deactivated/user.removed executions"
TGT=$(api POST /v2/actions/targets "$(wjson "{\"name\":\"mokibox-webhook\",\"restWebhook\":{\"interruptOnError\":false},\"endpoint\":\"$API_BASE/api/webhooks/zitadel\",\"timeout\":\"10s\"}")")
TGT_ID=$(echo "$TGT" | jqr "d['id']")
SIGN_KEY=$(echo "$TGT" | jqr "d.get('signingKey','')")
if [ -n "${TGT_ID:-}" ] && [ "$TGT_ID" != "None" ]; then
  echo "TARGET_ID=$TGT_ID" >> "$IDS"
  [ -n "$SIGN_KEY" ] && [ "$SIGN_KEY" != "None" ] && { echo "$SIGN_KEY" > "$SECDIR/zitadel-target-signing-key"; chmod 600 "$SECDIR/zitadel-target-signing-key"; }
  for EVENT in user.deactivated user.removed; do
    EXEC_BODY=$(printf '{"condition":{"event":{"event":"%s"}},"targets":["%s"]}' "$EVENT" "$TGT_ID")
    api PUT /v2/actions/executions "$(wjson "$EXEC_BODY")" >/dev/null
  done
  echo "  target $TGT_ID (deactivated + removed)"
else
  echo "  WARN target create skipped: $(echo "$TGT" | head -c 150)"
fi

mk_user() {
  # Deterministic demo passwords keep a fresh local setup in sync with
  # DEMO-LOKAL.md/TEMAN-LAN.md. These are local-only test accounts, never
  # production credentials.
  local pw
  case "$1" in
    test1) pw="MokiTest1-A" ;;
    test2) pw="MokiTest2-B" ;;
    *) pw=$(openssl rand -base64 18 | tr '+/' '-_') ;;
  esac
  local body; body="{\"username\":\"$1\",\"profile\":{\"given_name\":\"$1\",\"family_name\":\"MokiBox\"},\"email\":{\"email\":\"$1@example.local\",\"is_verified\":true},\"password\":{\"password\":\"$pw\",\"change_required\":false}}"
  local resp; resp=$(api POST /v2beta/users/human "$(wjson "$body")")
  local uid; uid=$(echo "$resp" | jqr "d.get('userId','')")
  if [ -n "$uid" ] && [ "$uid" != "None" ]; then
    echo "$1=$pw" >> "$SECDIR/test-user-passwords"
    echo "  $1 userId=$uid"
  else
    echo "  $1 FAILED: $(echo "$resp" | head -c 200)"
  fi
  chmod 600 "$SECDIR/test-user-passwords" 2>/dev/null || true
}
echo "[9] test users test1/test2"
: > "$SECDIR/test-user-passwords"
USERS=$(api POST /v2/users "$(wjson '{"userNameQuery":{"userName":"test","method":"TEXT_QUERY_METHOD_STARTS_WITH"}}')")
HAVE_T1=$(echo "$USERS" | jqr "any(u.get('username')=='test1' for u in d.get('result',[]))")
HAVE_T2=$(echo "$USERS" | jqr "any(u.get('username')=='test2' for u in d.get('result',[]))")
[ "$HAVE_T1" = "True" ] || mk_user test1
[ "$HAVE_T2" = "True" ] || mk_user test2

# Older demo accounts may still carry Zitadel's "change password on first
# login" flag. That interrupts the one-click chat demo, so reset the known
# demo passwords idempotently with changeRequired=false.
set_demo_password() {
  local name=$1 pw=$2 uid resp
  uid=$(echo "$USERS" | jqr "next((u['userId'] for u in d.get('result',[]) if u.get('username')=='$name'),'')")
  [ -n "$uid" ] && [ "$uid" != "None" ] || return 0
  resp=$(api POST "/v2/users/$uid/password" "$(wjson "{\"newPassword\":{\"password\":\"$pw\",\"changeRequired\":false}}")")
  echo "  $name password reset (changeRequired=false)"
}
set_demo_password test1 MokiTest1-A
set_demo_password test2 MokiTest2-B
printf 'test1=MokiTest1-A\ntest2=MokiTest2-B\n' > "$SECDIR/test-user-passwords"
chmod 600 "$SECDIR/test-user-passwords"

echo "[10] SUMMARY:"; cat "$IDS"
echo "Secrets dir: $SECDIR"
