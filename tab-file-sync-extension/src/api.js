import { storage } from "./storage.js";
// API client: session storage, automatic token refresh, authenticated requests.
import { API_BASE } from "./config.js";

const SESSION_KEY = "session";
const SKEW_MS = 30_000; // refresh slightly before the access token actually expires
const REFRESH_LOCK = "tabsync-refresh";

export class AuthError extends Error {
  constructor(message = "Not signed in") {
    super(message);
    this.name = "AuthError";
  }
}

export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

// ---------- session ----------

export async function getSession() {
  const { [SESSION_KEY]: session } = await storage.get(SESSION_KEY);
  return session || null;
}

// Stores the server's token response; expires_in becomes an absolute timestamp.
export async function saveSession(data) {
  const session = {
    access_token: data.access_token,
    refresh_token: data.refresh_token,
    expires_at: Date.now() + data.expires_in * 1000,
    user: data.user,
  };
  await storage.set({ [SESSION_KEY]: session });
  return session;
}

export async function clearSession() {
  await storage.remove(SESSION_KEY);
}

// ---------- single-flight refresh ----------
// Refresh tokens rotate and a reused one is rejected, so only one context (popup, service worker,
// offscreen document) may refresh at a time. Web Locks are shared by every page of the extension.

let localChain = Promise.resolve();
function withLock(name, fn) {
  if (globalThis.navigator?.locks) return navigator.locks.request(name, fn);
  const run = localChain.then(fn); // fallback: serialise within this context only
  localChain = run.catch(() => {});
  return run;
}

async function parse(res) {
  if (res.status === 204) return null;
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error || `HTTP ${res.status}`);
  return data;
}

// Returns a usable access token. Pass `stale` (a token that just got a 401) to force a refresh,
// unless another context has already replaced it.
export async function getAccessToken(stale = null) {
  const s = await getSession();
  if (!s) throw new AuthError();
  if (s.access_token !== stale && s.expires_at - SKEW_MS > Date.now()) return s.access_token;

  return withLock(REFRESH_LOCK, async () => {
    const cur = await getSession();
    if (!cur) throw new AuthError();
    if (cur.access_token !== stale && cur.expires_at - SKEW_MS > Date.now()) {
      return cur.access_token; // somebody else refreshed while we waited for the lock
    }
    const res = await fetch(`${API_BASE}/auth/refresh`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refresh_token: cur.refresh_token }),
    });
    if (res.status === 401 || res.status === 403) {
      await clearSession(); // refresh token is dead: the user has to sign in again
      throw new AuthError("Session expired. Please sign in again.");
    }
    const data = await parse(res); // network errors / 5xx throw without clearing the session
    return (await saveSession(data)).access_token;
  });
}

// ---------- requests ----------

// Unauthenticated POST (sign-in, logout).
export async function publicPost(path, body) {
  const res = await fetch(`${API_BASE}${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  return parse(res);
}

// Authenticated request; retries once with a fresh token on 401.
export async function api(method, path, body) {
  let token = await getAccessToken();
  for (let attempt = 0; ; attempt++) {
    const headers = { Authorization: `Bearer ${token}` };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const res = await fetch(`${API_BASE}${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (res.status === 401 && attempt === 0) {
      token = await getAccessToken(token);
      continue;
    }
    return parse(res);
  }
}