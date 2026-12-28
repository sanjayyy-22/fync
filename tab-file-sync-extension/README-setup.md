# Setup

The extension talks to your own `tab-sync-server` (see `../tab-sync-server/README.md`). Start that first.

1. **Server:** `cd ../tab-sync-server && cp .env.example .env`, fill it in, `docker compose up --build`.
2. **Pin the extension ID** (so the OAuth redirect URI never changes between machines):
   ```bash
   openssl genrsa -out key.pem 2048          # keep key.pem private, never commit it
   openssl rsa -in key.pem -pubout -outform DER | openssl base64 -A
   ```
   Paste the output into `manifest.json` as `"key": "<that string>"`.
3. `npm install && npm run build`, then load the `dist/` folder via `chrome://extensions` → Developer mode → Load unpacked.
   Copy the extension ID shown on the card.
4. **Google OAuth client** (Cloud Console → Credentials → Create credentials → OAuth client ID):
   type **Web application**, authorized redirect URI `https://<EXTENSION_ID>.chromiumapp.org/`.
   Put the client ID in `src/config.js` (`GOOGLE_CLIENT_ID`) and in the server's `.env`.
5. Fill in the rest of `src/config.js`: `API_BASE` (your server) and `S3_ORIGIN` (the server's `S3_PUBLIC_ENDPOINT`).
6. `npm run build`, click the reload icon on the extension card, then open the popup and sign in.
7. On the extension's **Details** page, turn on **Allow access to file URLs** (on every device).

## Tests

`npm test` runs an end-to-end test of the extension's modules against the real Go server
(fake Google + fake S3, mocked `chrome`). It needs Go and a throwaway Postgres database:

```bash
TEST_DATABASE_URL='postgres://user:pass@localhost:5432/tabsync_test?sslmode=disable' npm test
```
Without `TEST_DATABASE_URL` the test is skipped.