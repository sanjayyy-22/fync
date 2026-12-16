import { collection, onSnapshot, deleteDoc, doc, query, orderBy, limit } from "firebase/firestore";
import { signIn, signOut, watchAuth } from "../auth.js";
import { auth, db } from "../firebase.js";
import { deleteDownload } from "../storage.js";
import { getDeviceId, getDeviceName, setDeviceName } from "../device.js";
import { timeAgo, fmtBytes } from "../format.js";

const $ = (id) => document.getElementById(id);
const openDevices = new Set(); // keeps <details> expanded across live re-renders
let unsubDevices = null;
let unsubDownloads = null;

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

// ---------- Other devices' tabs ----------
function renderDevices(devices, uid) {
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
    summary.textContent = `${d.name} · ${tabs.length} tab${tabs.length === 1 ? "" : "s"} · ${timeAgo(d.updatedAt)}`;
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
    remove.addEventListener("click", () => deleteDoc(doc(db, "users", uid, "devices", d.id)).catch(showError));
    details.append(remove);

    li.append(details);
    list.append(li);
  }
}

async function startDevices(uid) {
  const selfId = await getDeviceId();
  unsubDevices = onSnapshot(
    collection(db, "users", uid, "devices"),
    (snap) => {
      const devices = snap.docs
        .map((d) => ({ id: d.id, ...d.data() }))
        .filter((d) => d.id !== selfId)
        .sort((a, b) => (b.updatedAt?.toMillis?.() ?? Infinity) - (a.updatedAt?.toMillis?.() ?? Infinity));
      renderDevices(devices, uid);
    },
    showError
  );
}

// ---------- Synced downloads ----------
function safeFilename(name) {
  return (name || "download").replace(/[\\/:*?"<>|]/g, "_").slice(0, 200);
}

function renderDownloads(items, uid) {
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
      a.href = d.url;
      a.textContent = d.name;
      a.title = "Download";
      a.addEventListener("click", (e) => {
        e.preventDefault();
        // Our background worker recognises this URL and won't re-upload it.
        chrome.downloads.download({ url: d.url, filename: safeFilename(d.name) });
      });
      main.append(a);
      meta.textContent = `${d.deviceName} · ${fmtBytes(d.size)} · ${timeAgo(d.createdAt)}`;
    } else {
      const span = document.createElement("span");
      span.textContent = d.name;
      main.append(span);
      meta.textContent = `${d.deviceName} · ${timeAgo(d.createdAt)} · `;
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
    del.addEventListener("click", () => deleteDownload(uid, d.id, d.storagePath).catch(showError));

    li.append(main, del);
    list.append(li);
  }
}

function startDownloads(uid) {
  unsubDownloads = onSnapshot(
    query(collection(db, "users", uid, "downloads"), orderBy("createdAt", "desc"), limit(30)),
    (snap) => renderDownloads(snap.docs.map((d) => ({ id: d.id, ...d.data() })), uid),
    showError
  );
}

function stopListening() {
  unsubDevices?.();
  unsubDownloads?.();
  unsubDevices = unsubDownloads = null;
}

// ---------- Wiring ----------
$("sign-in").addEventListener("click", async () => {
  showError(null);
  try {
    await signIn();
  } catch (err) {
    showError(err);
  }
});

$("sign-out").addEventListener("click", async () => {
  showError(null);
  try {
    // Remove this device's snapshot first (needs auth), so it doesn't linger as a ghost device.
    const user = auth.currentUser;
    if (user) {
      await deleteDoc(doc(db, "users", user.uid, "devices", await getDeviceId())).catch(() => {});
    }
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
    chrome.runtime.sendMessage({ type: "SYNC_NOW" }).catch(() => {});
    startDevices(user.uid);
    startDownloads(user.uid);
  } else {
    $("tabs-list").replaceChildren();
    $("downloads-list").replaceChildren();
  }
});
