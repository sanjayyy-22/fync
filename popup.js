import { signIn, signOut, watchAuth } from "../auth.js";

const $ = (id) => document.getElementById(id);

function showError(err) {
  const el = $("error");
  el.textContent = err ? String(err.message || err) : "";
  el.hidden = !err;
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
    await signOut();
  } catch (err) {
    showError(err);
  }
});

watchAuth((user) => {
  $("signed-out").hidden = !!user;
  $("signed-in").hidden = !user;
  $("sign-out").hidden = !user;
  if (user) $("user-email").textContent = user.email;
});
