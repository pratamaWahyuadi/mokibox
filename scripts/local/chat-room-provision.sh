#!/bin/bash
# Provision one ready-to-open encrypted Matrix room for the non-technical demo.
# The user only clicks "Masuk & Buka Chat"; no homeserver input, no room setup.
#
# Local:
#   bash scripts/local/chat-room-provision.sh
# VPS (run on the VPS, after Zitadel/Tuwunel are up):
#   LOCAL=0 bash scripts/local/chat-room-provision.sh
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

CA="${CA_FILE:-deploy/local/certs/ca/rootCA.pem}"
AUTH="${AUTH_BASE:-https://auth.mokibox.my.id}"
CHAT="${CHAT_BASE:-https://chat.mokibox.my.id}"
SERVER_NAME="${TUWUNEL_SERVER_NAME:-chat.mokibox.my.id}"
OUT="${MATRIX_ROOM_OUT:-deploy/local/demo/matrix-room.json}"
LOCAL="${LOCAL:-1}"
BOOTSTRAP_VOLUME="${ZITADEL_BOOTSTRAP_VOLUME:-zitadel_zitadel-bootstrap}"

CURL=(curl -sS)
if [ -f "$CA" ]; then
  CURL+=(--cacert "$CA")
fi
if [ "$LOCAL" = "1" ]; then
  CURL+=(--resolve chat.mokibox.my.id:443:127.0.0.1 --resolve auth.mokibox.my.id:443:127.0.0.1)
fi

LCPAT=$(docker run --rm -v "$BOOTSTRAP_VOLUME:/bs" alpine cat /bs/login-client.pat)
json_get() { python3 -c "import sys,json;d=json.load(sys.stdin);print(d$1)"; }

matrix_token() {
  local user=$1 pass=$2 jar loc loginui arid sess sid stok cb callback redir element login_token
  jar=$(mktemp)
  trap 'rm -f "$jar"' RETURN
  loc=$("${CURL[@]}" -c "$jar" -D - -o /dev/null \
    "$CHAT/_matrix/client/v3/login/sso/redirect?redirectUrl=$(python3 -c 'import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]+"/sso-boot.html",safe=""))' "$CHAT")" |
    awk 'BEGIN{IGNORECASE=1} /^location:/{print $2}' | tr -d '\r')
  loginui=$("${CURL[@]}" -o /dev/null -w '%{redirect_url}' "$loc")
  arid=$(printf '%s' "$loginui" | grep -oE 'authRequest=[A-Za-z0-9_]+' | cut -d= -f2)
  [ -n "$arid" ] || { echo "no Matrix authRequest for $user" >&2; return 1; }
  sess=$("${CURL[@]}" -X POST "$AUTH/v2/sessions" \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $LCPAT" \
    -d "{\"checks\":{\"user\":{\"loginName\":\"$user\"},\"password\":{\"password\":\"$pass\"}}}")
  sid=$(printf %s "$sess" | json_get "['sessionId']")
  stok=$(printf %s "$sess" | json_get "['sessionToken']")
  cb=$("${CURL[@]}" -X POST "$AUTH/v2/oidc/auth_requests/$arid" \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $LCPAT" \
    -d "{\"session\":{\"sessionId\":\"$sid\",\"sessionToken\":\"$stok\"}}")
  callback=$(printf %s "$cb" | json_get "['callbackUrl']")
  redir=$("${CURL[@]}" -b "$jar" -c "$jar" -D - -o /dev/null "$callback")
  element=$(printf '%s' "$redir" | awk 'BEGIN{IGNORECASE=1} /^location:/{print $2}' | tr -d '\r')
  login_token=$(printf '%s' "$element" | python3 -c 'import sys,urllib.parse;u=urllib.parse.urlparse(sys.stdin.read());print(urllib.parse.parse_qs(u.query)["loginToken"][0])')
  "${CURL[@]}" -X POST "$CHAT/_matrix/client/v3/login" \
    -H 'Content-Type: application/json' -d "{\"type\":\"m.login.token\",\"token\":\"$login_token\"}" |
    python3 -c 'import sys,json;print(json.load(sys.stdin)["access_token"])'
}

T1=$(matrix_token test1 MokiTest1-A)
T2=$(matrix_token test2 MokiTest2-B)
ROOM=""
if [ -f "$OUT" ]; then
  ROOM=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["room_id"])' "$OUT" 2>/dev/null || true)
  if [ -n "$ROOM" ]; then
    code=$("${CURL[@]}" -o /dev/null -w '%{http_code}' \
      -H "Authorization: Bearer $T1" "$CHAT/_matrix/client/v3/rooms/$ROOM/joined_members")
    enc=$("${CURL[@]}" -o /dev/null -w '%{http_code}' \
      -H "Authorization: Bearer $T1" "$CHAT/_matrix/client/v3/rooms/$ROOM/state/m.room.encryption")
    # Recreate the room if it is missing, inaccessible, or unencrypted.
    if [ "$code" != 200 ] || [ "$enc" != 200 ]; then
      "${CURL[@]}" -X POST "$CHAT/_matrix/client/v3/rooms/$ROOM/leave" \
        -H "Authorization: Bearer $T1" -H 'Content-Type: application/json' -d '{}' >/dev/null 2>&1 || true
      "${CURL[@]}" -X POST "$CHAT/_matrix/client/v3/rooms/$ROOM/leave" \
        -H "Authorization: Bearer $T2" -H 'Content-Type: application/json' -d '{}' >/dev/null 2>&1 || true
      ROOM=""
    fi
  fi
fi
if [ -z "$ROOM" ]; then
  CREATED=$("${CURL[@]}" -X POST "$CHAT/_matrix/client/v3/createRoom" \
    -H "Authorization: Bearer $T1" -H 'Content-Type: application/json' \
    -d "{\"name\":\"MokiBox Demo\",\"invite\":[\"@test2:$SERVER_NAME\"],\"preset\":\"private_chat\",\"initial_state\":[{\"type\":\"m.room.encryption\",\"state_key\":\"\",\"content\":{\"algorithm\":\"m.megolm.v1.aes-sha2\"}}]}")
  ROOM=$(printf %s "$CREATED" | json_get "['room_id']")
fi
# Join is idempotent; the second account opens the room directly, no invite step.
"${CURL[@]}" -X POST "$CHAT/_matrix/client/v3/rooms/$ROOM/join" \
  -H "Authorization: Bearer $T2" -H 'Content-Type: application/json' -d '{}' >/dev/null

mkdir -p "$(dirname "$OUT")"
CHAT="$CHAT" OUT="$OUT" ROOM="$ROOM" python3 - <<'PY'
import json, os, urllib.parse
room = os.environ["ROOM"]
chat = os.environ["CHAT"].rstrip("/")
redirect = urllib.parse.quote(chat + "/sso-boot.html#/room/" + room, safe="")
out = {
    "room_id": room,
    "login_url": chat + "/_matrix/client/v3/login/sso/redirect?redirectUrl=" + redirect,
    "room_url": chat + "/#/room/" + room,
}
with open(os.environ["OUT"], "w") as f:
    json.dump(out, f, indent=2)
    f.write("\n")
PY
echo "MATRIX_ROOM_OK $ROOM"
