import {
  GoogleAuthProvider,
  signInWithCredential,
  signOut as fbSignOut,
  onAuthStateChanged,
} from "firebase/auth/web-extension";
import { auth } from "./firebase.js";

function getGoogleToken(interactive) {
  return new Promise((resolve, reject) => {
    chrome.identity.getAuthToken({ interactive }, (token) => {
      if (chrome.runtime.lastError || !token) {
        reject(new Error(chrome.runtime.lastError?.message || "No token returned"));
      } else {
        resolve(token);
      }
    });
  });
}

export async function signIn() {
  const token = await getGoogleToken(true);
  const credential = GoogleAuthProvider.credential(null, token);
  const result = await signInWithCredential(auth, credential);
  return result.user;
}

export async function signOut() {
  // Revoke the cached Chrome token too, so the next sign-in is a clean one.
  try {
    const token = await getGoogleToken(false);
    await chrome.identity.removeCachedAuthToken({ token });
  } catch {
    /* no cached token, nothing to remove */
  }
  await fbSignOut(auth);
}

export function watchAuth(callback) {
  return onAuthStateChanged(auth, callback);
}
