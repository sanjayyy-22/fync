# tab-sync-server

Go backend for the Tab & File Sync Chrome extension. Replaces Firebase with:

| Concern | Implementation |
|---|---|
| Auth | Google ID token verified against Google's JWKS, then our own HS256 JWT (15 min) + rotating refresh token (30 days) |
| Data | Postgres (`users`, `devices`, `downloads`, `refresh_tokens`) |
| Files | Any S3-compatible store (MinIO locally; R2 / B2 / S3 in production) via presigned URLs |
| Live updates | Server-Sent Events on `GET /events` (payload-free "refetch" notifications) |
| Cleanup | Background job every 10 min: expired downloads, interrupted uploads, old refresh tokens |

No third-party Go dependencies except `github.com/lib/pq`. JWT, JWKS verification and S3 SigV4 presigning are implemented
with the standard library (the SigV4 code is tested against the signature published in the AWS docs).

## Quick start

1. **Google OAuth client** (Google Cloud Console → APIs & Services → Credentials → Create credentials → OAuth client ID):
   - Application type: **Web application** (not "Chrome extension" — we use `launchWebAuthFlow` + an ID token).
   - Authorized redirect URI: `https://<EXTENSION_ID>.chromiumapp.org/`
   - Put the client ID in `GOOGLE_CLIENT_ID`. Add your Gmail as a test user on the consent screen.
2. `cp .env.example .env` and fill it in (`JWT_SECRET`, `S3_SECRET_KEY`, `ALLOWED_EMAILS`, `GOOGLE_CLIENT_ID`).
3. `docker compose up --build`
4. `curl localhost:8080/healthz` → `{"status":"ok"}`

The bucket is created automatically on startup.

### Running in GitHub Codespaces
Your extension runs in Chrome on your own machine, so it must reach the Codespace over the forwarded URLs.
Forward ports **8080** and **9000**, set both to *Public* visibility, and set
`S3_PUBLIC_ENDPOINT` to the forwarded URL of port 9000 (`https://<name>-9000.app.github.dev`).
The extension's API base URL is the forwarded URL of port 8080.

## API

All routes except `/healthz` and `/auth/*` need `Authorization: Bearer <access_token>`.

| Method & path | Purpose |
|---|---|
| `POST /auth/google` | `{id_token, nonce}` → `{access_token, refresh_token, expires_in, user}` |
| `POST /auth/refresh` | `{refresh_token}` → new token pair (old refresh token is revoked) |
| `POST /auth/logout` | `{refresh_token}` → 204 |
| `PUT /devices/{id}` | `{name, platform, tabs:[{title,url}]}` → 204 (only http/https tabs kept, max 200) |
| `GET /devices` | `{devices:[...]}` |
| `DELETE /devices/{id}` | 204 |
| `POST /downloads` | `{device_id, device_name, name, size, mime}` → `201 {download, upload_url}` |
| `PATCH /downloads/{id}` | `{progress}` or `{status:"ready"}` (server verifies the object exists) or `{status:"failed", error}` |
| `GET /downloads` | `{downloads:[...]}` newest first (`?limit=`, max 100) |
| `GET /downloads/{id}/url` | `{url, expires_in}` presigned download link (10 min) |
| `DELETE /downloads/{id}` | removes the object and the row |
| `GET /events` | SSE stream; events `devices` / `downloads` mean "refetch that list" |

Upload flow: `POST /downloads` → `PUT` the bytes to `upload_url` → `PATCH {status:"ready"}`.

## Extension-side notes (for the client swap)

- **Sign-in:** use `chrome.identity.launchWebAuthFlow` with
  `https://accounts.google.com/o/oauth2/v2/auth?response_type=id_token&client_id=…&redirect_uri=<chrome.identity.getRedirectURL()>&scope=openid%20email&nonce=<random>`,
  read `id_token` from the redirect URL fragment, then `POST /auth/google` with the same nonce.
- **Refresh single-flight:** refresh tokens rotate and a reused token is rejected, so make sure only one context
  (popup *or* service worker) refreshes at a time — e.g. a lock in `chrome.storage.session`.
- **SSE:** `EventSource` can't send headers; use `fetch()` with a streaming body reader and the bearer token. Reconnect on close.
- **Presigned URLs:** give the extension `host_permissions` for the API and S3 origins so the uploads aren't blocked by CORS.

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `DATABASE_URL` | required | Postgres connection string |
| `GOOGLE_CLIENT_ID` | required | Must match the token's `aud` |
| `JWT_SECRET` | required | ≥ 32 chars |
| `S3_ENDPOINT` | required | Server → S3 (internal address) |
| `S3_PUBLIC_ENDPOINT` | = `S3_ENDPOINT` | Client → S3 (inside presigned URLs) |
| `S3_ACCESS_KEY` / `S3_SECRET_KEY` | required | |
| `S3_BUCKET` / `S3_REGION` | `tabsync` / `us-east-1` | |
| `ALLOWED_EMAILS` | empty (anyone) | Comma-separated allow-list |
| `ALLOWED_ORIGIN` | empty | CORS origin, e.g. `chrome-extension://<id>` |
| `RETENTION_DAYS` | 7 | |
| `MAX_UPLOAD_MB` | 100 | Enforced at create and again via HEAD at completion |
| `ACCESS_TTL_MINUTES` / `REFRESH_TTL_DAYS` | 15 / 30 | |
| `ADDR` | `:8080` | |

## Tests

```bash
go test ./...                                  # unit tests (JWT, Google verification, SigV4)
TEST_DATABASE_URL='postgres://user:pass@localhost:5432/tabsync_test?sslmode=disable' go test ./...   # + end-to-end API test
```
The end-to-end test uses a fake Google (real RSA-signed tokens) and a fake S3, with a real Postgres.
It truncates the tables, so point it at a throwaway database.

## Before exposing it to the internet

- Put it behind HTTPS (Caddy / Traefik / your platform's TLS) — tokens and presigned URLs must not travel in clear text.
- Set `ALLOWED_EMAILS`, and use real secrets for `JWT_SECRET` and MinIO.
- Add rate limiting (e.g. at the reverse proxy) and per-user quotas (device count, total stored bytes) — not implemented yet.
- Presigned PUT URLs can't cap upload size on their own; the size limit is enforced when the upload is marked ready (oversized objects are deleted).