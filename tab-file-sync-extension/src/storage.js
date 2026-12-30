async function call(op, arg) {
  if (chrome.storage) return chrome.storage.local[op](arg);
  const res = await chrome.runtime.sendMessage({ type: 'storage', op, arg });
  if (!res?.ok) throw new Error(res?.error ?? 'storage request failed');
  return res.value;
}

export const storage = {
  get: (keys) => call('get', keys),
  set: (items) => call('set', items),
  remove: (keys) => call('remove', keys),
};