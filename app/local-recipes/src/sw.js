/* Service worker for the Recipes PWA. Built by the swPlugin in
 * vite.config.js, which replaces __VERSION__ and __PRECACHE__.
 *
 * Strategy:
 *  - Pages: network first, so a deploy shows up on the next open; the
 *    cached app shell is the offline fallback. Responses that aren't a
 *    plain same-origin 200 (e.g. the SSO login redirect) are passed through
 *    untouched and never cached.
 *  - /assets/*: content-hashed, so cache first, forever.
 *  - GET /api/*: network first, falling back to the last good response so
 *    recipes stay readable offline (e.g. cooking with flaky kitchen wifi).
 *  - Everything else static: stale-while-revalidate.
 */
const VERSION = '__VERSION__'
const PRECACHE = __PRECACHE__
const SHELL = `shell-${VERSION}`
const ASSETS = 'assets-v1'
const API = 'api-v1'
const STATIC = 'static-v1'

const isPlainOk = (res) => res && res.ok && res.type === 'basic' && !res.redirected

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      const shell = await caches.open(SHELL)
      const assets = await caches.open(ASSETS)
      // Fetch individually and skip failures: if the SSO session has
      // expired, the shell request redirects and shouldn't break install.
      await Promise.all(
        PRECACHE.map(async (url) => {
          try {
            const res = await fetch(url, { cache: 'no-cache' })
            if (!isPlainOk(res)) return
            await (url.startsWith('/assets/') ? assets : shell).put(url === '/' ? '/index.html' : url, res)
          } catch {
            /* offline during install: cached lazily later */
          }
        }),
      )
      await self.skipWaiting()
    })(),
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keep = new Set([SHELL, ASSETS, API, STATIC])
      for (const name of await caches.keys()) {
        if (!keep.has(name)) await caches.delete(name)
      }
      // Drop hashed assets no longer referenced by this build.
      const assets = await caches.open(ASSETS)
      const current = new Set(PRECACHE.filter((u) => u.startsWith('/assets/')))
      for (const req of await assets.keys()) {
        if (!current.has(new URL(req.url).pathname)) await assets.delete(req)
      }
      await self.clients.claim()
    })(),
  )
})

async function networkFirst(request, cacheName, cacheKey = request) {
  const cache = await caches.open(cacheName)
  try {
    const res = await fetch(request)
    if (isPlainOk(res)) cache.put(cacheKey, res.clone())
    return res
  } catch (err) {
    const cached = await cache.match(cacheKey)
    if (cached) return cached
    throw err
  }
}

async function cacheFirst(request, cacheName) {
  const cache = await caches.open(cacheName)
  const cached = await cache.match(request)
  if (cached) return cached
  const res = await fetch(request)
  if (isPlainOk(res)) cache.put(request, res.clone())
  return res
}

async function staleWhileRevalidate(request, cacheName) {
  const cache = await caches.open(cacheName)
  const cached = await cache.match(request)
  const refresh = fetch(request)
    .then((res) => {
      if (isPlainOk(res)) cache.put(request, res.clone())
      return res
    })
    .catch(() => cached)
  return cached || refresh
}

self.addEventListener('fetch', (event) => {
  const { request } = event
  if (request.method !== 'GET') return
  const url = new URL(request.url)
  if (url.origin !== self.location.origin) return

  if (request.mode === 'navigate') {
    event.respondWith(
      (async () => {
        try {
          const res = await fetch(request)
          // Login redirects (opaqueredirect) and errors pass straight through.
          if (isPlainOk(res) && (res.headers.get('content-type') || '').includes('text/html')) {
            const shell = await caches.open(SHELL)
            shell.put('/index.html', res.clone())
          }
          return res
        } catch {
          const cached = await caches.match('/index.html')
          return (
            cached ||
            new Response('<!doctype html><meta name="viewport" content="width=device-width"><title>Offline</title><p style="font:16px system-ui;padding:24px">You\'re offline and Recipes hasn\'t been cached yet.</p>', {
              headers: { 'Content-Type': 'text/html; charset=utf-8' },
            })
          )
        }
      })(),
    )
    return
  }

  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(cacheFirst(request, ASSETS))
    return
  }
  if (url.pathname.startsWith('/api/')) {
    event.respondWith(networkFirst(request, API))
    return
  }
  if (url.pathname === '/sw.js') return
  event.respondWith(staleWhileRevalidate(request, STATIC))
})
