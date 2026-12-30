// Uploads one file: register it, PUT the bytes to the presigned URL, mark it ready.
// Failures are recorded on the server so every device's popup can show them.
import { api } from "./api.js";
import { MAX_UPLOAD_BYTES } from "./constants.js";
import { fmtBytes } from "./format.js";

// XHR (not fetch) because only XHR reports upload progress.
export function xhrPut(url, blob, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(Math.round((100 * e.loaded) / e.total));
    };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) return resolve();
      const code = xhr.responseText.match(/<Code>(.*?)<\/Code>/)?.[1] ?? xhr.responseText.slice(0, 100);
      reject(new Error(`Storage upload failed (HTTP ${xhr.status}: ${code})`));
    };
    xhr.onerror = () => reject(new Error("Network error while uploading"));
    xhr.send(blob);
  });
}

export async function uploadFile({ deviceId, deviceName, name, size, mime, readBlob, put = xhrPut }) {
  const tooBig = size > MAX_UPLOAD_BYTES;
  // An oversized file is still registered (with size 0) so the failure shows up in the popup.
  const { download, upload_url: uploadUrl } = await api("POST", "/downloads", {
    device_id: deviceId,
    device_name: deviceName,
    name,
    size: tooBig ? 0 : Math.max(size || 0, 0),
    mime: mime || "",
  });
  const patch = (body) => api("PATCH", `/downloads/${download.id}`, body);

  try {
    if (tooBig) throw new Error(`Too large (${fmtBytes(size)}, limit ${fmtBytes(MAX_UPLOAD_BYTES)})`);
    const blob = await readBlob();
    if (blob.size > MAX_UPLOAD_BYTES) {
      throw new Error(`Too large (${fmtBytes(blob.size)}, limit ${fmtBytes(MAX_UPLOAD_BYTES)})`);
    }

    let lastReport = 0;
    await put(uploadUrl, blob, (pct) => {
      const now = Date.now();
      if (pct >= 100 || now - lastReport < 1000) return; // ~1 update per second
      lastReport = now;
      patch({ progress: pct }).catch(() => { });
    });
    await patch({ status: "ready" });
    return { ok: true, id: download.id };
  } catch (e) {
    const error = String(e.message || e).slice(0, 300);
    await patch({ status: "failed", error }).catch(() => { });
    return { ok: false, id: download.id, error };
  }
}