import { api, AuthError } from "../api.js";
import { signIn, signOut, watchAuth } from "../auth.js";
import { connectEvents } from "../sse.js";
import { getDeviceId, getDeviceName, setDeviceName } from "../device.js";
import { timeAgo, fmtBytes } from "../format.js";

const $ = (id) => document.getElementById(id);
const openDevices = new Set(); // keeps <details> expanded across live re-renders
let stopEvents = null;

function showError(err) {
  const el = $("error");
  el.textContent = err ? String(err.message || err) : "";
  el.hidden = !err;
}

function openTab(url) {
  if (/^https?:\/\//i.test(url)) chrome.tabs.create({ url });
}

function emptyItem(text) {
  const li = document.createElement("li");
  li.className = "muted";
  li.textContent = text;
  return li;
}

// Runs `fn`, and if called again while running, runs once more afterwards (no overlapping fetches).
function coalesce(fn) {
  let running = false;
  let again = false;
  return async () => {
    if (running) {
      again = true;
      return;
    }
    running = true;
    try {
      do {
        again = false;
        await fn();
      } while (again);
    } finally {
      running = false;
    }
  };
}

// ---------- Other devices' tabs ----------
function renderDevices(devices) {
  const list = $("tabs-list");
  list.replaceChildren();
  if (!devices.length) {
    list.append(emptyItem("No other devices yet. Sign in on another device."));
    return;
  }

  for (const d of devices) {
    const tabs = d.tabs || [];
    const li = document.createElement("li");
    const details = document.createElement("details");
    details.open = openDevices.has(d.id);
    details.addEventListener("toggle", () => {
      if (details.open) openDevices.add(d.id);
      else openDevices.delete(d.id);
    });

    const summary = document.createElement("summary");
    summary.textContent = `${d.name} · ${tabs.length} tab${tabs.length === 1 ? "" : "s"} · ${timeAgo(d.updated_at)}`;
    details.append(summary);

    const ul = document.createElement("ul");
    ul.className = "tab-links";
    for (const t of tabs) {
      const item = document.createElement("li");
      const a = document.createElement("a");
      a.href = t.url;
      a.textContent = t.title;
      a.title = t.url;
      a.addEventListener("click", (e) => {
        e.preventDefault();
        openTab(t.url);
      });
      item.append(a);
      ul.append(item);
    }
    details.append(ul);

    const remove = document.createElement("button");
    remove.className = "small";
    remove.textContent = "Remove device";
    remove.addEventListener("click", () => api("DELETE", `/devices/${d.id}`).catch(showError));
    details.append(remove);

    li.append(details);
    list.append(li);
  }
}

const loadDevices = coalesce(async () => {
  try {
    const selfId = await getDeviceId();
    const { devices } = await api("GET", "/devices");
    renderDevices(devices.filter((d) => d.id !== selfId));
  } catch (e) {
    if (!(e instanceof AuthError)) showError(e);
  }
});

// ---------- Synced downloads ----------
function safeFilename(name) {
  return (name || "download").replace(/[\\/:*?"<>|]/g, "_").slice(0, 200);
}

function renderDownloads(items) {
  const list = $("downloads-list");
  list.replaceChildren();
  if (!items.length) {
    list.append(emptyItem("Nothing yet. Downloads from any device show up here."));
    return;
  }

  for (const d of items) {
    const li = document.createElement("li");
    li.className = "dl";

    const main = document.createElement("div");
    main.className = "dl-main";

    const meta = document.createElement("div");
    meta.className = "dl-meta muted";

    if (d.status === "ready") {
      const a = document.createElement("a");
      a.href = "#";
      a.textContent = d.name;
      a.title = "Download";
      a.addEventListener("click", async (e) => {
        e.preventDefault();
        try {
          // A fresh presigned URL each time; our background worker recognises it and won't re-upload.
          const { url } = await api("GET", `/downloads/${d.id}/url`);
          chrome.downloads.download({ url, filename: safeFilename(d.name) });
        } catch (err) {
          showError(err);
        }
      });
      main.append(a);
      meta.textContent = `${d.device_name} · ${fmtBytes(d.size)} · ${timeAgo(d.created_at)}`;
    } else if (d.status === "uploading") {
      const span = document.createElement("span");
      span.textContent = d.name;
      main.append(span);
      meta.textContent = `${d.device_name} · Uploading ${d.progress ?? 0}%`;
      const bar = document.createElement("progress");
      bar.max = 100;
      bar.value = d.progress ?? 0;
      main.append(bar);
    } else {
      const span = document.createElement("span");
      span.textContent = d.name;
      main.append(span);
      meta.textContent = `${d.device_name} · ${timeAgo(d.created_at)} · `;
      const err = document.createElement("span");
      err.className = "error";
      err.textContent = `Failed: ${d.error || "unknown error"}`;
      meta.append(err);
    }
    main.append(meta);

    const del = document.createElement("button");
    del.className = "small";
    del.textContent = "✕";
    del.title = "Delete from cloud";
    del.addEventListener("click", () => api("DELETE", `/downloads/${d.id}`).catch(showError));

    li.append(main, del);
    list.append(li);
  }
}

const loadDownloads = coalesce(async () => {
  try {
    const { downloads } = await api("GET", "/downloads");
    renderDownloads(downloads);
  } catch (e) {
    if (!(e instanceof AuthError)) showError(e);
  }
});

function stopListening() {
  stopEvents?.();
  stopEvents = null;
}

// ---------- Wiring ----------
$("sign-in").addEventListener("click", async () => {
  showError(null);
  try {
    await signIn(); // watchAuth below reacts to the new session
  } catch (err) {
    showError(err);
  }
});

$("sign-out").addEventListener("click", async () => {
  showError(null);
  try {
    // Remove this device's snapshot first (needs auth), so it doesn't linger as a ghost device.
    await api("DELETE", `/devices/${await getDeviceId()}`).catch(() => {});
    await signOut();
  } catch (err) {
    showError(err);
  }
});

$("save-name").addEventListener("click", async () => {
  await setDeviceName($("device-name").value);
  $("device-name").value = await getDeviceName();
});

$("sync-downloads").addEventListener("change", (e) => {
  chrome.storage.local.set({ syncDownloads: e.target.checked });
});

const parseExts = (s) =>
  s.split(/[\s,]+/).map((e) => e.replace(/^\./, "").toLowerCase()).filter(Boolean);

$("save-ignore").addEventListener("click", async () => {
  const exts = parseExts($("ignore-ext").value);
  await chrome.storage.local.set({ ignoreExtensions: exts });
  $("ignore-ext").value = exts.join(", ");
});

window.addEventListener("pagehide", stopListening);

watchAuth(async (user) => {
  $("signed-out").hidden = !!user;
  $("signed-in").hidden = !user;
  $("sign-out").hidden = !user;
  stopListening();
  if (user) {
    $("user-email").textContent = user.email;
    $("device-name").value = await getDeviceName();
    const { syncDownloads = true } = await chrome.storage.local.get("syncDownloads");
    $("sync-downloads").checked = syncDownloads;
    const { ignoreExtensions = [] } = await chrome.storage.local.get("ignoreExtensions");
    $("ignore-ext").value = ignoreExtensions.join(", ");
    chrome.runtime.sendMessage({ type: "SYNC_NOW" }).catch(() => {});
    // The stream announces "devices"/"downloads" on connect and on every change.
    stopEvents = connectEvents((topic) => {
      if (topic === "devices") loadDevices();
      else if (topic === "downloads") loadDownloads();
    });
  } else {
    $("tabs-list").replaceChildren();
    $("downloads-list").replaceChildren();
  }
});