#!/usr/bin/env python3
"""Full live-chat realtime probe (local QC / VPS staging).

Exercises the same path a browser uses:

  REST token -> WebSocket through the edge (aaPanel/local nginx) ->
  Centrifugo server-side subscription -> gateway publish (HTTP API) ->
  publication push over the socket.

It also checks the moderation and stream-ended publications:
  1. Guest connection token opens a WebSocket and Centrifugo reports the
     stream channel in `connect.subs` (the browser never subscribes itself).
  2. A viewer REST send produces a `message` push with the same
     client_msg_id.
  3. A host delete produces a `message_deleted` push.
  4. Stopping the stream produces a `stream_ended` push.
  5. A guest token refresh keeps the same subject (same `guest_id`) and a
     socket refresh with the new token is accepted (no 3500 close).
  6. More than 10 concurrent guest connections succeed: the per-user cap
     (`CENTRIFUGO_CONNECTION_LIMIT=10`) is distinct from the node-wide cap
     (`CENTRIFUGO_CLIENT_CONNECTION_LIMIT`, default 200).

This script is intentionally outside the Go test suite (websocket-client is
not a project dependency). It is a QC tool, not part of the gateway build.

Usage:
  SSL_CERT_FILE=deploy/local/certs/ca/rootCA.pem \
  SMOKE_CHAT_HOST_TOKEN="$(bash scripts/local/token.sh test1 MokiTest1-A)" \
  SMOKE_CHAT_VIEWER_TOKEN="$(bash scripts/local/token.sh test2 MokiTest2-B)" \
  python3 scripts/local/live_chat_ws_probe.py

Optional env:
  API_BASE_URL             default https://api.mokibox.my.id
  CENTRIFUGO_WS_ORIGIN     default https://api.mokibox.my.id
  SMOKE_CHAT_KEEP_STREAM   "1" leaves the stream open for manual UI tests
"""
import base64
import json
import os
import ssl
import sys
import time
import urllib.error
import urllib.request
import uuid

try:
    import websocket
except ImportError:
    sys.exit("missing dependency: pip install websocket-client")


BASE = os.environ.get("API_BASE_URL", "https://api.mokibox.my.id").rstrip("/")
HOST_TOKEN = os.environ.get("SMOKE_CHAT_HOST_TOKEN", "")
VIEWER_TOKEN = os.environ.get("SMOKE_CHAT_VIEWER_TOKEN", "")
CA_FILE = os.environ.get("SSL_CERT_FILE", "")
ORIGIN = os.environ.get("CENTRIFUGO_WS_ORIGIN", "https://api.mokibox.my.id")

if not HOST_TOKEN or not VIEWER_TOKEN:
    sys.exit("SMOKE_CHAT_HOST_TOKEN and SMOKE_CHAT_VIEWER_TOKEN are required")

ctx = ssl.create_default_context(cafile=CA_FILE) if CA_FILE else ssl.create_default_context()
PASS = 0
FAIL = 0


def check(name, cond, detail=""):
    global PASS, FAIL
    if cond:
        PASS += 1
        print(f"  PASS  {name}")
    else:
        FAIL += 1
        print(f"  FAIL  {name}: {detail}")


def api(method, path, token="", payload=None):
    data = None
    headers = {}
    if payload is not None:
        data = json.dumps(payload).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, context=ctx, timeout=15) as resp:
            raw = resp.read()
            return resp.status, json.loads(raw) if raw else {}
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            body = json.loads(raw) if raw else {}
        except ValueError:
            body = {"raw": raw.decode("utf-8", "replace")}
        return e.code, body


def api_retry_429(method, path, token="", payload=None, attempts=5, delay=4):
    """Retry write endpoints that share the per-user live write limiter.

    QC runs the HTTP smoke and this WebSocket probe back-to-back with the same
    test host account; the create/stop limiter is deliberately tight (burst 5,
    0.1 rps), so a token refill can take a few seconds after earlier runs.
    """
    status, body = 0, {}
    for attempt in range(attempts):
        status, body = api(method, path, token, payload)
        if status != 429 or attempt == attempts - 1:
            return status, body
        time.sleep(delay)
    return status, body


def err_code(body):
    return (body.get("error") or {}).get("code", "")


def jwt_payload(token):
    part = token.split(".")[1]
    part += "=" * (-len(part) % 4)
    return json.loads(base64.urlsafe_b64decode(part))


def ws_url_for(token_info):
    url = token_info.get("ws_url") or ""
    if url.startswith("ws://") or url.startswith("wss://"):
        return url
    # Fallback for old deployments that only expose API_BASE_URL.
    return BASE.replace("https://", "wss://").replace("http://", "ws://") + "/centrifugo/connection/websocket"


def wait_push(ws, predicate, label, timeout=10):
    deadline = time.time() + timeout
    while time.time() < deadline:
        ws.settimeout(max(0.1, deadline - time.time()))
        try:
            frame = json.loads(ws.recv())
        except websocket.WebSocketTimeoutException:
            break
        if predicate(frame):
            return frame
    raise TimeoutError(f"timed out waiting for {label}")


def main():
    stream_id = ""
    ended = False
    ws = None

    status, body = api_retry_429("POST", "/api/live/streams", HOST_TOKEN,
                                 {"title": "ws-probe-" + str(int(time.time()))})
    if status != 201:
        sys.exit(f"create stream failed: {status} {body}")
    stream_id = body["data"]["stream"]["id"]
    channel = "live:" + stream_id
    print(f"stream {stream_id} channel {channel}")

    try:
        guest_id = str(uuid.uuid4())
        status, body = api("GET", f"/api/live/streams/{stream_id}/chat/token?guest_id={guest_id}")
        check("guest token issued", status == 200 and body.get("data", {}).get("read_only") is True, f"{status} {body}")
        info = body.get("data", {})
        check("guest token channel matches", info.get("channel") == channel, str(info.get("channel")))

        # Token refresh must keep the same guest subject. Centrifugo rejects a
        # token whose sub differs from the connection's sub (3500) and the
        # client then stops reconnecting, so every token request of one
        # browser session must send the same guest_id.
        subjects = set()
        for _ in range(2):
            status, body = api("GET", f"/api/live/streams/{stream_id}/chat/token?guest_id={guest_id}")
            token = body.get("data", {}).get("token", "")
            subjects.add(jwt_payload(token).get("sub") if token else None)
        check("guest refresh keeps subject", subjects == {"guest:" + guest_id}, str(subjects))

        status, body = api("GET", f"/api/live/streams/{stream_id}/chat/token?guest_id=bukan-uuid")
        check("guest_id must be a UUID", status == 400, f"{status} {body}")

        status, body = api("GET", f"/api/live/streams/{stream_id}/chat/messages?limit=50")
        check("history is public", status == 200, f"{status} {body}")

        ws = websocket.create_connection(
            ws_url_for(info),
            timeout=10,
            origin=ORIGIN,
            sslopt={"ca_certs": CA_FILE} if CA_FILE else None,
        )
        ws.send(json.dumps({"id": 1, "connect": {"token": info["token"]}}))
        connect = wait_push(ws, lambda f: f.get("id") == 1 and "connect" in f, "connect response")
        subs = (connect.get("connect") or {}).get("subs") or {}
        check("server-side subscription active", channel in subs, json.dumps(connect))
        check("history recovery available", bool((subs.get(channel) or {}).get("recoverable")), json.dumps(subs))

        # Refresh the socket with a freshly minted token for the SAME subject
        # (what a browser does at token expiry). Centrifugo v6 accepts `refresh`
        # on an existing connection: same sub is accepted, a different sub is
        # closed with 3500. So token requests of one browser session must send
        # the same guest_id.
        status, body = api("GET", f"/api/live/streams/{stream_id}/chat/token?guest_id={guest_id}")
        fresh_token = body.get("data", {}).get("token", "")
        fresh_info = jwt_payload(fresh_token) if fresh_token else {}
        ws.send(json.dumps({"id": 2, "refresh": {"token": fresh_token}}))
        reply2 = wait_push(ws, lambda f: f.get("id") == 2, "refresh reply")
        check("socket refresh accepted with same subject", "refresh" in reply2 and not reply2.get("error"), json.dumps(reply2))
        check("new token same subject", fresh_info.get("sub") == "guest:" + guest_id, str(fresh_info.get("sub")))

        # The per-user cap (10) must not stop distinct guests from connecting.
        # The node-wide cap defaults to 200, well above this 15-guest burst.
        conns = []
        connected = 0
        try:
            for _ in range(15):
                g = str(uuid.uuid4())
                # Token rate limit is 1 req/s with burst 20 per IP; retry once
                # so a busy local QC run does not flake this check.
                status, body = 0, {}
                for attempt in range(3):
                    status, body = api("GET", f"/api/live/streams/{stream_id}/chat/token?guest_id={g}")
                    if status != 429 or attempt == 2:
                        break
                    time.sleep(2)
                if status != 200:
                    continue
                ti = body.get("data", {})
                try:
                    c = websocket.create_connection(
                        ws_url_for(ti), timeout=10, origin=ORIGIN,
                        sslopt={"ca_certs": CA_FILE} if CA_FILE else None,
                    )
                except Exception:
                    continue
                c.send(json.dumps({"id": 1, "connect": {"token": ti["token"]}}))
                rep = wait_push(c, lambda f: f.get("id") == 1 and ("connect" in f or "error" in f), "connect reply")
                if "connect" in rep and not rep.get("error"):
                    connected += 1
                conns.append(c)
        finally:
            for c in conns:
                try:
                    c.close()
                except Exception:
                    pass
        check("more than 10 concurrent guests connect", connected == 15, f"{connected}/15 connected")

        client_id = str(uuid.uuid4())
        status, body = api("POST", f"/api/live/streams/{stream_id}/chat/messages", VIEWER_TOKEN,
                           {"client_msg_id": client_id, "body": "ws probe hello"})
        check("viewer REST send", status == 201, f"{status} {body}")
        if status != 201:
            raise RuntimeError(f"viewer send failed: {status} {body}")
        sent_response = body.get("data", {}).get("message", {})
        message_id = sent_response.get("id")
        author_id = (sent_response.get("author") or {}).get("id", "")
        check("send response carries author.id", bool(author_id), f"{sent_response}")

        push = wait_push(
            ws,
            lambda f: f.get("push", {}).get("pub", {}).get("data", {}).get("type") == "message"
            and f.get("push", {}).get("pub", {}).get("data", {}).get("message", {}).get("client_msg_id") == client_id,
            "message publication",
        )
        sent = push["push"]["pub"]["data"]["message"]
        check("message push matches row", sent.get("id") == message_id, f"{sent} vs {message_id}")
        check("message push carries author.id", (sent.get("author") or {}).get("id") == author_id,
              f"push author={sent.get('author')} response author.id={author_id}")

        status, _ = api("DELETE", f"/api/live/streams/{stream_id}/chat/messages/{message_id}", HOST_TOKEN)
        check("host delete", status == 204, str(status))
        push = wait_push(
            ws,
            lambda f: f.get("push", {}).get("pub", {}).get("data", {}).get("type") == "message_deleted"
            and f.get("push", {}).get("pub", {}).get("data", {}).get("message_id") == message_id,
            "delete publication",
        )
        check("delete push received", True, "")

        status, body = api_retry_429("POST", f"/api/live/streams/{stream_id}/stop", HOST_TOKEN)
        check("stream stop", status == 200, f"{status} {body}")
        ended = True
        wait_push(
            ws,
            lambda f: f.get("push", {}).get("pub", {}).get("data", {}).get("type") == "stream_ended",
            "stream_ended publication",
        )
        check("stream_ended push received", True, "")

        status, body = api("POST", f"/api/live/streams/{stream_id}/chat/messages", VIEWER_TOKEN,
                           {"client_msg_id": str(uuid.uuid4()), "body": "after end"})
        check("send after end is 409", status == 409 and err_code(body) == "LIVE_CHAT_STREAM_ENDED", f"{status} {body}")
    finally:
        if ws is not None:
            try:
                ws.close()
            except Exception:
                pass
        if stream_id and not ended and os.environ.get("SMOKE_CHAT_KEEP_STREAM") != "1":
            api_retry_429("POST", f"/api/live/streams/{stream_id}/stop", HOST_TOKEN)

    print(f"\n{PASS} passed, {FAIL} failed")
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
