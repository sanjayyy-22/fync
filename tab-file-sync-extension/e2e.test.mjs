// End-to-end test: the extension's real modules (api, auth, tabs, transfer, sse) talk to the real Go server.
// Fake Google (signs real RS256 ID tokens) and fake S3 run in this process; `chrome` is mocked.
//
// Needs: TEST_DATABASE_URL (a throwaway Postgres DB) and either Go installed or TABSYNC_SERVER_BIN set.
//   TEST_DATABASE_URL='postgres://user:pass@localhost:5432/tabsync_test?sslmode=disable' npm test
import { describe, it, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const SKIP = process.env.TEST_DATABASE_URL ? false : "TEST_DATABASE_URL not set";
const CLIENT_ID = "test-client-id.apps.googleusercontent.com";
const EMAIL = `e2e-${Date.now()}@example.com`;
const b64u = (b) => Buffer.from(b).toString("base64url");

// ---------- fakes ----------
const { publicKey, privateKey } = crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });

function mintIdToken(email, nonce, aud = CLIENT_ID) {
  const header = b64u(JSON.stringify({ alg: "RS256", typ: "JWT", kid: "k1" }));
  const now = Math.floor(Date.now() / 1000);
  const payload = b64u(JSON.stringify({
    iss: "https://accounts.google.com", aud, sub: `sub-${email}`, email, email_verified: true, nonce,
    iat: now, exp: now + 3600,
  }));
  const sig = crypto.sign("RSA-SHA256", Buffer.from(`${header}.${payload}`), privateKey);
  return `${header}.${payload}.${b64u(sig)}`;
}

const listen = (server) => new Promise((r) => server.listen(0, "127.0.0.1", () => r(server.address().port)));

function fakeGoogleJwks() {
  const jwk = publicKey.export({ format: "jwk" });
  return http.createServer((_req, res) => {
    res.setHeader("Content-Type", "application/json");
    res.setHeader("Cache-Control", "public, max-age=3600");
    res.end(JSON.stringify({ keys: [{ kid: "k1", kty: "RSA", alg: "RS256", use: "sig", n: jwk.n, e: jwk.e }] }));
  });
}

function fakeS3(objects) {
  return http.createServer((req, res) => {
    const url = new URL(req.url, "http://x");
    if (!url.searchParams.get("X-Amz-Signature")) { res.statusCode = 403; return res.end(); }
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const p = decodeURIComponent(url.pathname);
      if (req.method === "PUT") {
        if (p.split("/").length > 2) objects.set(p, Buffer.concat(chunks));
        res.statusCode = 200; return res.end();
      }
      const obj = objects.get(p);
      if (req.method === "DELETE") { objects.delete(p); res.statusCode = 204; return res.end(); }
      if (!obj) { res.statusCode = 404; return res.end(); }
      res.setHeader("Content-Length", obj.length);
      res.statusCode = 200;
      res.end(req.method === "HEAD" ? undefined : obj);
    });
  });
}

function makeChrome(tabs) {
  const store = new Map();
  const listeners = new Set();
  const notify = (changes) => listeners.forEach((l) => l(changes, "local"));
  return {
    storage: {
      local: {
        async get(key) {
          const keys = Array.isArray(key) ? key : [key];
          return Object.fromEntries(keys.filter((k) => store.has(k)).map((k) => [k, structuredClone(store.get(k))]));
        },
        async set(obj) {
          const changes = {};
          for (const [k, v] of Object.entries(obj)) { changes[k] = { oldValue: store.get(k), newValue: v }; store.set(k, structuredClone(v)); }
          notify(changes);
        },
        async remove(key) { store.delete(key); notify({ [key]: { oldValue: 1 } }); },
      },
      onChanged: { addListener: (l) => listeners.add(l), removeListener: (l) => listeners.delete(l) },
    },
    identity: {
      getRedirectURL: () => "https://testextension.chromiumapp.org/",
      async launchWebAuthFlow({ url }) {
        const u = new URL(url);
        assert.equal(u.searchParams.get("client_id"), CLIENT_ID);
        assert.equal(u.searchParams.get("response_type"), "id_token");
        assert.equal(u.searchParams.get("redirect_uri"), "https://testextension.chromiumapp.org/");
        return `https://testextension.chromiumapp.org/#id_token=${mintIdToken(EMAIL, u.searchParams.get("nonce"))}`;
      },
    },
    tabs: { query: async () => tabs },
  };
}

async function waitUntil(cond, ms = 4000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (await cond()) return;
    await new Promise((r) => setTimeout(r, 25));
  }
  assert.fail("timed out waiting for condition");
}

// ---------- the test ----------
describe("extension against the real server", { skip: SKIP }, () => {
  let srvProc, jwksSrv, s3Srv, tmp, m, API_BASE;
  const objects = new Map();
  const tabsFixture = [
    { url: "https://example.com/a", title: "Example" },
    { url: "chrome://settings", title: "Settings" },
    { url: "https://secret.example/x", title: "Private", incognito: true },
  ];

  before(async () => {
    jwksSrv = fakeGoogleJwks();
    s3Srv = fakeS3(objects);
    const jwksPort = await listen(jwksSrv);
    const s3Port = await listen(s3Srv);

    // Build (or reuse) the Go server.
    let bin = process.env.TABSYNC_SERVER_BIN;
    tmp = fs.mkdtempSync(path.join(os.tmpdir(), "tabsync-e2e-"));
    if (!bin) {
      bin = path.join(tmp, "server");
      execFileSync("go", ["build", "-o", bin, "."], { cwd: path.resolve(here, "../../tab-sync-server"), stdio: "inherit" });
    }

    const probe = net.createServer();
    const apiPort = await listen(probe);
    API_BASE = `http://127.0.0.1:${apiPort}`;
    await new Promise((r) => probe.close(r));

    srvProc = spawn(bin, [], {
      env: {
        ...process.env,
        ADDR: `127.0.0.1:${apiPort}`,
        DATABASE_URL: process.env.TEST_DATABASE_URL,
        JWT_SECRET: "0123456789abcdef0123456789abcdef",
        GOOGLE_CLIENT_ID: CLIENT_ID,
        GOOGLE_JWKS_URL: `http://127.0.0.1:${jwksPort}/`,
        S3_ENDPOINT: `http://127.0.0.1:${s3Port}`,
        S3_ACCESS_KEY: "ak", S3_SECRET_KEY: "sk", S3_BUCKET: "tabsync",
      },
      stdio: ["ignore", "ignore", "inherit"],
    });
    await waitUntil(async () => {
      try { return (await fetch(`http://127.0.0.1:${apiPort}/healthz`)).ok; } catch { return false; }
    }, 15000);

    // Copy src/ with a test config, so the production config.js stays untouched.
    fs.cpSync(path.resolve(here, "../src"), path.join(tmp, "src"), { recursive: true });
    fs.writeFileSync(path.join(tmp, "package.json"), '{"type":"module"}');
    fs.writeFileSync(path.join(tmp, "src/config.js"), `
      export const API_BASE = "http://127.0.0.1:${apiPort}";
      export const GOOGLE_CLIENT_ID = "${CLIENT_ID}";
      export const S3_ORIGIN = "http://127.0.0.1:${s3Port}";
    `);

    globalThis.chrome = makeChrome(tabsFixture);
    if (!globalThis.navigator) globalThis.navigator = { platform: "TestOS" };
    const load = (f) => import(pathToFileURL(path.join(tmp, "src", f)).href);
    m = {
      api: await load("api.js"), auth: await load("auth.js"), tabs: await load("tabs.js"),
      transfer: await load("transfer.js"), sse: await load("sse.js"), device: await load("device.js"),
      constants: await load("constants.js"),
    };
  });

  after(() => {
    srvProc?.kill();
    jwksSrv?.close();
    s3Srv?.close();
    s3Srv?.closeAllConnections?.();
    if (tmp) fs.rmSync(tmp, { recursive: true, force: true });
  });

  it("signs in through launchWebAuthFlow and stores a session", async () => {
    assert.equal(await m.api.getSession(), null);
    const user = await m.auth.signIn();
    assert.equal(user.email, EMAIL);
    const s = await m.api.getSession();
    assert.ok(s.access_token && s.refresh_token && s.expires_at > Date.now());
  });

  it("syncs tabs (internal and incognito tabs are not sent)", async () => {
    await m.tabs.syncTabs({ force: true });
    const { devices } = await m.api.api("GET", "/devices");
    assert.equal(devices.length, 1);
    assert.deepEqual(devices[0].tabs, [{ title: "Example", url: "https://example.com/a" }]);
  });

  it("refreshes an expired token exactly once for concurrent requests", async () => {
    const s = await m.api.getSession();
    await chrome.storage.local.set({ session: { ...s, expires_at: 0 } });
    const realFetch = globalThis.fetch;
    let refreshCalls = 0;
    globalThis.fetch = (u, o) => { if (String(u).endsWith("/auth/refresh")) refreshCalls++; return realFetch(u, o); };
    try {
      await Promise.all(Array.from({ length: 5 }, () => m.api.api("GET", "/devices")));
    } finally {
      globalThis.fetch = realFetch;
    }
    assert.equal(refreshCalls, 1);
    const after = await m.api.getSession();
    assert.notEqual(after.refresh_token, s.refresh_token); // rotated
  });

  it("recovers from a 401 by refreshing and retrying", async () => {
    const s = await m.api.getSession();
    await chrome.storage.local.set({ session: { ...s, access_token: "garbage", expires_at: Date.now() + 3600_000 } });
    const { devices } = await m.api.api("GET", "/devices");
    assert.equal(devices.length, 1);
    assert.notEqual((await m.api.getSession()).access_token, "garbage");
  });

  it("uploads a file and downloads it back through presigned URLs", async () => {
    const put = async (url, blob, onProgress) => {
      onProgress(50);
      const r = await fetch(url, { method: "PUT", body: blob });
      assert.equal(r.status, 200);
    };
    const deviceId = await m.device.getDeviceId();
    const res = await m.transfer.uploadFile({
      deviceId, deviceName: "Test box", name: "hello.txt", size: 5, mime: "text/plain",
      readBlob: async () => new Blob(["hello"]), put,
    });
    assert.equal(res.ok, true);

    const { downloads } = await m.api.api("GET", "/downloads");
    const d = downloads.find((x) => x.id === res.id);
    assert.equal(d.status, "ready");
    assert.equal(d.size, 5);
    const { url } = await m.api.api("GET", `/downloads/${d.id}/url`);
    assert.equal(await (await fetch(url)).text(), "hello");
  });

  it("records a visible failure for oversized files and unreadable files", async () => {
    const deviceId = await m.device.getDeviceId();
    const big = await m.transfer.uploadFile({
      deviceId, deviceName: "Test box", name: "huge.iso", size: m.constants.MAX_UPLOAD_BYTES + 1, mime: "",
      readBlob: async () => { throw new Error("should not be read"); },
    });
    assert.equal(big.ok, false);
    assert.match(big.error, /Too large/);

    const unreadable = await m.transfer.uploadFile({
      deviceId, deviceName: "Test box", name: "nope.txt", size: 3, mime: "",
      readBlob: async () => { throw new Error("Couldn't read the file"); },
    });
    assert.equal(unreadable.ok, false);

    const { downloads } = await m.api.api("GET", "/downloads");
    assert.equal(downloads.find((x) => x.id === big.id).status, "failed");
    assert.match(downloads.find((x) => x.id === unreadable.id).error, /Couldn't read/);
  });

  it("receives live events over SSE, including the resync on connect", async () => {
    const events = [];
    const stop = m.sse.connectEvents((t) => events.push(t));
    await waitUntil(() => events.includes("devices") && events.includes("downloads"));
    events.length = 0;
    await m.api.api("PUT", "/devices/other-device-1", { name: "Other", platform: "X", tabs: [] });
    await waitUntil(() => events.includes("devices"));
    stop();
  });

  it("signs out: the session is gone and the refresh token is revoked", async () => {
    const s = await m.api.getSession();
    await m.auth.signOut();
    assert.equal(await m.api.getSession(), null);
    await assert.rejects(m.api.api("GET", "/devices"), m.api.AuthError);
    // The server must have revoked the refresh token, not just us forgetting it.
    const r = await fetch(`${API_BASE}/auth/refresh`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refresh_token: s.refresh_token }),
    });
    assert.equal(r.status, 401);
  });
});