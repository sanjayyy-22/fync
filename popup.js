import { collection, onSnapshot, deleteDoc, doc } from "firebase/firestore";
import { signIn, signOut, watchAuth } from "../auth.js";
import { auth, db } from "../firebase.js";
import { getDeviceId, getDeviceName, setDeviceName } from "../device.js";

const $ = (id) => document.getElementById(id);
const openDevices = new Set(); // keeps <details> expanded across live re-renders
let unsubscribe = null;

function showError(err) {
  const el = $("error");
  el.textContent = err ? String(err.message || err) : "";
  el.hidden = !err;
}

function timeAgo(ts) {
  if (!ts) return "just now"; // pending server timestamp
  const s = Math.max(0, Math.floor((Date.now() - ts.toMillis()) / 1000));
  if (s < 60) return "just now";
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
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
    remove.addEventListener("click", () =>
      deleteDoc(doc(db, "users", uid, "devices", d.id)).catch(showError)
    );
    details.append(remove);

    li.append(details);
    list.append(li);
  }
}

async function startListening(uid) {
  stopListening();
  const selfId = await getDeviceId();
  unsubscribe = onSnapshot(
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

function stopListening() {
  if (unsubscribe) unsubscribe();
  unsubscribe = null;
}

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

watchAuth(async (user) => {
  $("signed-out").hidden = !!user;
  $("signed-in").hidden = !user;
  $("sign-out").hidden = !user;
  if (user) {
    $("user-email").textContent = user.email;
    $("device-name").value = await getDeviceName();
    chrome.runtime.sendMessage({ type: "SYNC_NOW" }).catch(() => {});
    startListening(user.uid);
  } else {
    stopListening();
    $("tabs-list").replaceChildren();
  }
});
