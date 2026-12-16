// Step 1: placeholder service worker.
// Step 2 adds tab-snapshot syncing; step 3 adds download handling + offscreen upload.
chrome.runtime.onInstalled.addListener(() => {
  console.log("Tab & File Sync installed");
});
