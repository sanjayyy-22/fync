# Step 1 setup

1. `npm install && npm run build`
2. Edit `src/config.js` with your Firebase web config.
3. chrome://extensions -> Developer mode -> Load unpacked -> select the `dist/` folder.
4. Copy the extension ID, create an OAuth client (type: Chrome Extension) in Google Cloud Console,
   paste the client_id into `manifest.json`, then `npm run build` and reload the extension.
5. Open the popup and click "Sign in with Google".

Tip: add a `"key"` field to manifest.json (from a packed .pem) so your extension ID stays stable
across machines; the OAuth client is tied to that ID.
