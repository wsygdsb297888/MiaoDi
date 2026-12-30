/* 豆猫 - Service Worker（离线缓存）
 *
 * 注意：Service Worker 仅在「安全上下文」生效（HTTPS 或 localhost）。
 * 局域网 http://IP 环境下浏览器会将其视为不安全源，SW 不会激活，
 * 但不会影响主功能（仅离线打开缓存页面的能力不可用）。
 * 如需局域网完全启用，请配置 HTTPS/自签证书，或使用 localhost 调试。
 */
// 版本号变更会触发 activate 里的旧缓存清理。改了缓存策略必须递增。
const CACHE = 'miaodi-pixel-v9';
// 初始化时预缓存的"核心资源"（首页离线下仍可打开）
const CORE = [
  '/',
  '/manifest.json',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/sprites/cat-logo.png',
  '/sprites/cat-idle.png',
  '/sprites/cat-run.png',
  '/sprites/cat-sleep.png',
  '/sprites/cat-meow.png',
  '/sprites/cat-walk.png',
];

// 安装：预缓存核心资源，并跳过等待立即接管
self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE)
      .then((cache) => cache.addAll(CORE))
      .then(() => self.skipWaiting())
  );
});

// 激活：清理旧版本缓存
self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(
        keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))
      ))
      .then(() => self.clients.claim())
  );
});

// 敏感路径：绝不能写入 Cache Storage。
// /__status 返回连接验证码与内嵌 token 的二维码，/api/* 是认证接口；
// 一旦被缓存，同机其它用户或后续会话可能从缓存里直接读到口令。
function isSensitive(url) {
  return url.pathname.startsWith('/__') ||
    url.pathname.startsWith('/api/') ||
    url.pathname === '/ws';
}

// 拦截请求：同源 GET 采用「网络优先 + 离线兜底 + 回写缓存」。
// 必须网络优先：若缓存优先，页面更新后用户会一直拿到旧版 HTML
self.addEventListener('fetch', (event) => {
  const { request } = event;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return; // 仅处理同源请求

  // 敏感请求完全不经过 SW：直接放行，既不缓存也不离线兜底
  if (isSensitive(url)) return;

  event.respondWith(
    fetch(request)
      .then((resp) => {
        // 成功响应回写缓存，供下次离线使用
        if (resp && resp.ok) {
          const clone = resp.clone();
          caches.open(CACHE).then((cache) => cache.put(request, clone));
        }
        return resp;
      })
      .catch(() => caches.open(CACHE).then((cache) => cache.match(request)))
  );
});