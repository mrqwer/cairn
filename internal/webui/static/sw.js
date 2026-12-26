// cairn's service worker: it makes the app installable and does nothing
// else. Network only: no cache, no API call touched. When the laptop does
// not answer a page navigation, it shows a short note instead of the
// browser's error page.
const OFFLINE = '<!DOCTYPE html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">' +
  '<title>cairn</title><body style="margin:0;display:grid;place-items:center;min-height:100vh;background:#0f0f0f;color:#d8d8d8;font:16px system-ui,sans-serif;text-align:center">' +
  '<p style="max-width:20em;padding:1em">The laptop is not reachable. cairn needs it on and on Tailscale.</p>';
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));
self.addEventListener('fetch', (e) => {
  if (e.request.mode === 'navigate') {
    e.respondWith(fetch(e.request).catch(() => new Response(OFFLINE, { status: 503, headers: { 'Content-Type': 'text/html; charset=utf-8' } })));
  }
});
