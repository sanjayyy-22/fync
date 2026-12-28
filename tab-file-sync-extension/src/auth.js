import { GOOGLE_CLIENT_ID } from "./config.js";
import { clearSession, getSession, publicPost, saveSession } from "./api.js";

function randomNonce() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

// Google sign-in via an OpenID Connect ID token, verified by our backend, which then issues its own session.
export async function signIn() {
  const nonce = randomNonce();
  const params = new URLSearchParams({
    client_id: GOOGLE_CLIENT_ID,
    response_type: "id_token",
    redirect_uri: chrome.identity.getRedirectURL(),
    scope: "openid email",
    nonce,
    prompt: "select_account",
  });
  const redirect = await chrome.identity.launchWebAuthFlow({
    url: `https://accounts.google.com/o/oauth2/v2/auth?${params}`,
    interactive: true,
  });
  const fragment = new URLSearchParams(new URL(redirect).hash.slice(1));
  const idToken = fragment.get("id_token");
  if (!idToken) throw new Error(fragment.get("error") || "Google sign-in was cancelled");

  const data = await publicPost("/auth/google", { id_token: idToken, nonce });
  await saveSession(data);
  return data.user;
}

export async function signOut() {
  const s = await getSession();
  if (s) await publicPost("/auth/logout", { refresh_token: s.refresh_token }).catch(() => {});
  await clearSession();
}

// Calls back with the signed-in user (or null) now, and whenever the signed-in user changes.
export function watchAuth(callback) {
  let lastId; // undefined = nothing emitted yet
  const emit = async () => {
    const s = await getSession();
    const id = s?.user?.id ?? null;
    if (id === lastId) return; // token refreshes also rewrite the session: ignore those
    lastId = id;
    callback(s ? s.user : null);
  };
  emit();
  const listener = (changes, area) => {
    if (area === "local" && changes.session) emit();
  };
  chrome.storage.onChanged.addListener(listener);
  return () => chrome.storage.onChanged.removeListener(listener);
}