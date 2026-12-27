// Menyimpan kerangka aplikasi supaya tetap terbuka saat server tidak terjangkau.
// Selalu mengutamakan jaringan. API, WebSocket, dan unduhan tidak pernah disimpan.
const CACHE = "kontrol-pc-v11";
const SHELL = ["/", "/style.css?v=11", "/app.js?v=11", "/manifest.json", "/fonts/inter.woff2", "/icons/icon-192.png"];

self.addEventListener("install", (ev) => {
  ev.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener("activate", (ev) => {
  ev.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (ev) => {
  const url = new URL(ev.request.url);
  if (ev.request.method !== "GET" || url.origin !== location.origin) return;
  // Kunci "/" dipakai untuk halaman, sehingga token ?qr= tidak ikut tersimpan.
  const key = ev.request.mode === "navigate" && url.pathname === "/" ? "/" : url.pathname + url.search;
  if (!SHELL.includes(key)) return;
  ev.respondWith(
    fetch(ev.request)
      .then((res) => {
        if (res.ok) {
          const copy = res.clone();
          ev.waitUntil(caches.open(CACHE).then((c) => c.put(key, copy)));
        }
        return res;
      })
      .catch(async () => (await caches.match(key)) || Response.error())
  );
});
