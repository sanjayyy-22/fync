// Offscreen document: has a DOM (so XHR/Blob work) and isn't killed after 30s like the service worker.
// Does the heavy lifting: read the downloaded file, upload it to Storage, write the Firestore record.
import { ref, uploadBytesResumable, getDownloadURL } from "firebase/storage";
import { collection, doc, getDocs, query, setDoc, serverTimestamp, Timestamp, where } from "firebase/firestore";
import { auth, db } from "./firebase.js";
import { storage, deleteDownload } from "./storage.js";
import { getDeviceId, getDeviceName } from "./device.js";
import { RETENTION_DAYS, MAX_UPLOAD_BYTES } from "./constants.js";
import { fmtBytes } from "./format.js";

let active = 0;
let idleTimer;

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg?.target !== "offscreen") return; // ignore messages meant for other contexts
  sendResponse({ ok: true }); // ack immediately; the work continues in the background
  run(msg).catch((e) => console.error("offscreen task failed", e));
});

async function run(msg) {
  clearTimeout(idleTimer);
  active++;
  try {
    if (msg.type === "UPLOAD") await uploadDownload(msg.item);
    else if (msg.type === "CLEANUP") await cleanup();
  } finally {
    active--;
    if (active === 0) {
      // Close ourselves once idle; the service worker re-creates us when needed.
      idleTimer = setTimeout(() => {
        if (active === 0) window.close();
      }, 10_000);
    }
  }
}

function basename(path) {
  return path.split(/[\\/]/).pop() || "download";
}

function toFileUrl(path) {
  let p = path.replace(/\\/g, "/");
  if (!p.startsWith("/")) p = "/" + p; // Windows: C:/... -> /C:/...
  return "file://" + encodeURI(p).replace(/#/g, "%23").replace(/\?/g, "%3F");
}

async function readDownload(item) {
  const errors = [];

  // 1) Read the file straight from disk (needs "Allow access to file URLs" on the extension).
  try {
    const r = await fetch(toFileUrl(item.filename));
    if (r.ok) return await r.blob();
    errors.push(`disk: HTTP ${r.status}`);
  } catch (e) {
    errors.push(`disk: ${e.message}`);
  }

  // 2) Fall back to re-fetching the original URL with the browser's cookies (best effort).
  const src = item.finalUrl || item.url;
  if (/^https?:/i.test(src || "")) {
    try {
      const r = await fetch(src, { credentials: "include" });
      if (r.ok) return await r.blob();
      errors.push(`url: HTTP ${r.status}`);
    } catch (e) {
      errors.push(`url: ${e.message}`);
    }
  }

  throw new Error(`Couldn't read the file. Enable "Allow access to file URLs" for this extension. (${errors.join("; ")})`);
}

async function uploadDownload(item) {
  await auth.authStateReady();
  const user = auth.currentUser;
  if (!user) return;

  const [deviceId, deviceName] = await Promise.all([getDeviceId(), getDeviceName()]);
  const name = basename(item.filename);
  const id = `${deviceId}_${crypto.randomUUID()}`;
  const docRef = doc(db, "users", user.uid, "downloads", id);
  const base = {
    name,
    deviceId,
    deviceName,
    createdAt: serverTimestamp(),
    expiresAt: Timestamp.fromMillis(Date.now() + RETENTION_DAYS * 86_400_000),
  };

  try {
    if (item.fileSize > MAX_UPLOAD_BYTES) {
      throw new Error(`Too large (${fmtBytes(item.fileSize)}, limit ${fmtBytes(MAX_UPLOAD_BYTES)})`);
    }
    const blob = await readDownload(item);
    if (blob.size > MAX_UPLOAD_BYTES) {
      throw new Error(`Too large (${fmtBytes(blob.size)}, limit ${fmtBytes(MAX_UPLOAD_BYTES)})`);
    }

    const storagePath = `users/${user.uid}/downloads/${id}/${name}`;
    const task = uploadBytesResumable(ref(storage, storagePath), blob, {
      contentType: item.mime || blob.type || "application/octet-stream",
    });
    await task;
    // Tokenized, unguessable URL: works on other devices without needing to sign in to Storage.
    const url = await getDownloadURL(task.snapshot.ref);

    await setDoc(docRef, {
      ...base,
      status: "ready",
      size: blob.size,
      mime: item.mime || blob.type || "",
      storagePath,
      url,
    });
  } catch (e) {
    console.error("upload failed", e);
    await setDoc(docRef, { ...base, status: "failed", error: String(e.message || e).slice(0, 300) }).catch(() => {});
  }
}

// Deletes records (and their files) older than RETENTION_DAYS.
async function cleanup() {
  await auth.authStateReady();
  const user = auth.currentUser;
  if (!user) return;
  const q = query(collection(db, "users", user.uid, "downloads"), where("expiresAt", "<", Timestamp.now()));
  const snap = await getDocs(q);
  for (const d of snap.docs) {
    try {
      await deleteDownload(user.uid, d.id, d.data().storagePath);
    } catch (e) {
      console.error("cleanup failed for", d.id, e);
    }
  }
}
