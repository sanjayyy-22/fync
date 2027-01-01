// Edit these three values for your deployment.

// Base URL of your tab-sync-server (no trailing slash).
export const API_BASE = "https://fync-11rk.onrender.com";

// The *Web application* OAuth client ID from Google Cloud Console.
// Its authorized redirect URI must be chrome.identity.getRedirectURL(), i.e. https://<extension-id>.chromiumapp.org/
export const GOOGLE_CLIENT_ID = "146161054322-s2q51t6gaehu77oakhi8ahrft1na8rle.apps.googleusercontent.com";

// Public address of your S3-compatible storage (same value as S3_PUBLIC_ENDPOINT on the server).
// Used so downloads of synced files are never re-uploaded.
export const S3_ORIGIN = "https://s3.us-east-005.backblazeb2.com";