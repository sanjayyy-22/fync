import { getStorage, ref, deleteObject } from "firebase/storage";
import { deleteDoc, doc } from "firebase/firestore";
import { app, db } from "./firebase.js";

export const storage = getStorage(app);

// Deletes the stored file (if any) and its Firestore record.
export async function deleteDownload(uid, id, storagePath) {
  if (storagePath) {
    try {
      await deleteObject(ref(storage, storagePath));
    } catch (e) {
      if (e?.code !== "storage/object-not-found") throw e;
    }
  }
  await deleteDoc(doc(db, "users", uid, "downloads", id));
}
