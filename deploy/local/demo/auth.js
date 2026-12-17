// Shared Zitadel PKCE auth + API helper for the local MokiBox demo.
// Uses the public SPA client (no secret). Token kept in sessionStorage.
const AUTH = {
  issuer: "https://auth.mokibox.my.id",
  clientId: "", // loaded from /api/docs/config.json (per environment)
  redirectUri: location.origin + "/demo/callback.html",
  scope: "openid profile email",
};

// The SPA client ID is environment-specific (local Zitadel vs VPS Zitadel).
// Fetch it from the gateway so the same static demo works on both.
let spaClientIdPromise = null;
async function spaClientId() {
  if (AUTH.clientId) return AUTH.clientId;
  if (!spaClientIdPromise) {
    spaClientIdPromise = fetch("/api/docs/config.json", { cache: "no-store" })
      .then((r) => r.json())
      .then((j) => {
        if (!j.oauth_client_id) throw new Error("SPA client ID belum dikonfigurasi di server");
        AUTH.clientId = j.oauth_client_id;
        return AUTH.clientId;
      });
  }
  return spaClientIdPromise;
}

function b64url(buf) {
  return btoa(String.fromCharCode(...new Uint8Array(buf)))
    .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
async function pkce() {
  const v = b64url(crypto.getRandomValues(new Uint8Array(32)).buffer);
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(v));
  return { verifier: v, challenge: b64url(digest) };
}
function token() { return sessionStorage.getItem("mb_token"); }
function setToken(t) { sessionStorage.setItem("mb_token", t); }
function logout() { sessionStorage.clear(); location.href = "/demo/"; }

async function login(returnTo) {
  sessionStorage.setItem("mb_return", returnTo || location.pathname);
  const clientId = await spaClientId();
  const { verifier, challenge } = await pkce();
  sessionStorage.setItem("mb_verifier", verifier);
  const state = b64url(crypto.getRandomValues(new Uint8Array(16)).buffer);
  sessionStorage.setItem("mb_state", state);
  const url = AUTH.issuer + "/oauth/v2/authorize?" + new URLSearchParams({
    client_id: clientId, response_type: "code", scope: AUTH.scope,
    redirect_uri: AUTH.redirectUri, state,
    // Always show the Zitadel login form; never silently reuse the previous
    // browser session (important when switching between demo accounts).
    prompt: "login",
    code_challenge: challenge, code_challenge_method: "S256",
  });
  location.href = url;
}

// Called on callback.html
async function finishLogin() {
  const p = new URLSearchParams(location.search);
  const code = p.get("code");
  const expectedState = sessionStorage.getItem("mb_state");
  if (!code) { document.body.textContent = "No code in callback"; return; }
  // The state parameter binds this callback to the login started in this tab;
  // accepting a callback without it would allow login CSRF/code substitution.
  if (!expectedState || p.get("state") !== expectedState) {
    document.body.textContent = "Login ditolak: state tidak cocok. Mulai login ulang dari halaman demo.";
    return;
  }
  const verifier = sessionStorage.getItem("mb_verifier");
  if (!verifier) { document.body.textContent = "Login ditolak: verifier tidak ditemukan. Mulai login ulang."; return; }
  const clientId = await spaClientId();
  const body = new URLSearchParams({
    grant_type: "authorization_code", code,
    redirect_uri: AUTH.redirectUri,
    client_id: clientId,
    code_verifier: verifier,
  });
  const r = await fetch(AUTH.issuer + "/oauth/v2/token", {
    method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body,
  });
  const j = await r.json();
  if (!j.access_token) { document.body.textContent = "Login failed: " + JSON.stringify(j); return; }
  sessionStorage.removeItem("mb_state");
  sessionStorage.removeItem("mb_verifier");
  setToken(j.access_token);
  location.href = sessionStorage.getItem("mb_return") || "/demo/";
}

// Turn the API error envelope into a message a demo user can act on.
// The backend puts field failures in error.details; dropping them made a
// missing description look like a generic "request body failed validation".
function apiError(data, status) {
  // The gateway wraps failures in {error:{...}}, but accept a flat body too so
  // an older proxy or a non-gateway response still produces a usable message.
  const err = (data && typeof data === "object" && (data.error || data)) || {};
  const base = (err && err.message) || (err && err.code) || ("HTTP " + status);
  const raw = err && (Array.isArray(err.details) ? err.details : (err.details ? [err.details] : []));
  const details = (raw || []).map((d) => {
    if (d && typeof d === "object") {
      return (d.field ? d.field + ": " : "") + (d.message || JSON.stringify(d));
    }
    return String(d);
  }).filter(Boolean);
  let message = details.length ? base + " (" + details.join("; ") + ")" : base;
  if (status === 429) {
    // The gateway uses RATE_LIMITED for both its burst limiter and the daily
    // marketplace quota, so the message is the only distinguishing signal.
    if (/listing quota/i.test(base)) {
      message = "Batas listing harian tercapai (maks. 20 per 24 jam).";
    } else {
      message = "Terlalu cepat, coba lagi sebentar. " + message;
    }
  }
  const e = new Error(message);
  e.status = status;
  if (err && err.code) e.code = err.code;
  if (err && err.details) e.details = err.details;
  return e;
}

// Authenticated API call against the gateway.
async function api(path, opts = {}) {
  const t = token();
  if (!t) throw new Error("not logged in");
  const headers = Object.assign({ "Authorization": "Bearer " + t }, opts.headers || {});
  if (opts.json !== undefined) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.json);
  }
  const r = await fetch(path, Object.assign({}, opts, { headers }));
  const text = await r.text();
  let data = null; try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!r.ok) throw apiError(data, r.status);
  return data;
}

// Public API call that attaches the Bearer token when present. Used by the
// live-chat token endpoint, which must also work for anonymous viewers.
async function apiOptional(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  const t = token();
  if (t) headers["Authorization"] = "Bearer " + t;
  if (opts.json !== undefined) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.json);
  }
  const r = await fetch(path, Object.assign({}, opts, { headers }));
  const text = await r.text();
  let data = null; try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!r.ok) throw apiError(data, r.status);
  return data;
}
function requireAuth() {
  if (!token()) { login(); return false; }
  return true;
}
function el(id) { return document.getElementById(id); }
function esc(s) { return String(s == null ? "" : s).replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c])); }
