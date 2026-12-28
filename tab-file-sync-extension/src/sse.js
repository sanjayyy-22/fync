// Live updates: a fetch-based Server-Sent Events client (EventSource can't send an Authorization header).
// Events carry no data: "devices" / "downloads" just mean "refetch that list".
import { API_BASE } from "./config.js";
import { AuthError, getAccessToken } from "./api.js";

const IDLE_TIMEOUT_MS = 70_000; // the server pings every 25s; silence longer than this means a dead connection
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function pump(body, onEvent, onActivity) {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  let event = "";
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return;
    onActivity();
    buf += decoder.decode(value, { stream: true });
    let nl;
    while ((nl = buf.indexOf("\n")) >= 0) {
      const line = buf.slice(0, nl).replace(/\r$/, "");
      buf = buf.slice(nl + 1);
      if (line.startsWith("event:")) event = line.slice(6).trim();
      else if (line === "") {
        if (event) onEvent(event);
        event = "";
      }
    }
  }
}

// Connects and keeps reconnecting (with backoff) until the returned stop() is called or the user signs out.
// After every (re)connect it emits both topics once, so nothing missed while offline stays stale.
export function connectEvents(onEvent) {
  let stopped = false;
  let controller = null;
  let watchdog = null;

  (async () => {
    let backoff = 1000;
    while (!stopped) {
      try {
        const token = await getAccessToken();
        controller = new AbortController();
        const res = await fetch(`${API_BASE}/events`, {
          headers: { Authorization: `Bearer ${token}`, Accept: "text/event-stream" },
          signal: controller.signal,
        });
        if (res.status === 401) {
          await getAccessToken(token); // refresh, then retry after the backoff below
          throw new Error("unauthorized");
        }
        if (!res.ok || !res.body) throw new Error(`HTTP ${res.status}`);
        backoff = 1000;
        onEvent("devices");
        onEvent("downloads");
        const arm = () => {
          clearTimeout(watchdog);
          watchdog = setTimeout(() => controller.abort(), IDLE_TIMEOUT_MS);
        };
        arm();
        await pump(res.body, onEvent, arm);
      } catch (e) {
        if (stopped || e instanceof AuthError) return;
      } finally {
        clearTimeout(watchdog);
      }
      if (stopped) return;
      await sleep(backoff);
      backoff = Math.min(backoff * 2, 30_000);
    }
  })();

  return () => {
    stopped = true;
    clearTimeout(watchdog);
    controller?.abort();
  };
}