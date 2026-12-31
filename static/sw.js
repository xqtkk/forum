// Service worker: makes the forum installable and shows a friendly page
// when there is no connection. Pages are always fetched from the network
// (they are personal and change often); only the shared design files and
// uploaded images are kept for offline use.
const CACHE = 'forum-v13';
const OFFLINE = '/static/offline.html';
const PRECACHE = [OFFLINE, '/static/app.css?v=12', '/static/theme.js?v=12', '/static/app.js?v=12', '/static/favicon.svg?v=12', '/static/icon-192.png?v=12'];

self.addEventListener('install', event => {
  event.waitUntil(caches.open(CACHE).then(cache => cache.addAll(PRECACHE)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', event => {
  event.waitUntil(caches.keys().then(keys => Promise.all(keys.filter(key => key !== CACHE).map(key => caches.delete(key)))).then(() => self.clients.claim()));
});

self.addEventListener('fetch', event => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (request.mode === 'navigate') {
    event.respondWith(fetch(request).catch(() => caches.match(OFFLINE)));
    return;
  }
  if (url.pathname === '/notifications/stream' || url.pathname === '/notifications/count') return;
  if (url.pathname.startsWith('/static/') || url.pathname.startsWith('/uploads/')) {
    // Show the cached copy at once and refresh it in the background.
    event.respondWith(caches.open(CACHE).then(cache => cache.match(request).then(cached => {
      const fresh = fetch(request).then(response => {
        if (response.ok) cache.put(request, response.clone());
        return response;
      }).catch(() => cached);
      return cached || fresh;
    })));
  }
});
