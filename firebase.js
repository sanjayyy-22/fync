import { initializeApp } from "firebase/app";
// The web-extension entry point avoids loading remote scripts, which MV3 blocks.
import { getAuth } from "firebase/auth/web-extension";
import { getFirestore } from "firebase/firestore";
import { firebaseConfig } from "./config.js";

export const app = initializeApp(firebaseConfig);
export const auth = getAuth(app);
export const db = getFirestore(app);
