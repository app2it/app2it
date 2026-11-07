// app2it static site server (DECISIONS.md D59). Serves the files under the
// configured directory of this bundle on $PORT. GET and HEAD only.
import { createServer } from 'node:http';
import { createReadStream } from 'node:fs';
import { readFile, realpath, stat } from 'node:fs/promises';
import { extname, join, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const config = JSON.parse(await readFile(new URL('./runtime.json', import.meta.url), 'utf8'));
const bundle = fileURLToPath(new URL('..', import.meta.url));
const root = await realpath(join(bundle, config.dir || '.'));
const types = {
  '.html': 'text/html; charset=utf-8', '.htm': 'text/html; charset=utf-8', '.css': 'text/css; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8', '.mjs': 'text/javascript; charset=utf-8', '.json': 'application/json',
  '.map': 'application/json', '.txt': 'text/plain; charset=utf-8', '.xml': 'application/xml', '.svg': 'image/svg+xml',
  '.png': 'image/png', '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.gif': 'image/gif', '.webp': 'image/webp',
  '.avif': 'image/avif', '.ico': 'image/x-icon', '.woff': 'font/woff', '.woff2': 'font/woff2', '.ttf': 'font/ttf',
  '.otf': 'font/otf', '.wasm': 'application/wasm', '.pdf': 'application/pdf', '.mp4': 'video/mp4', '.webm': 'video/webm',
  '.mp3': 'audio/mpeg', '.webmanifest': 'application/manifest+json',
};

// resolve returns the regular file for a URL path inside root, or null. The
// real path must stay inside root, so symlinks cannot reach other files.
async function resolve(pathname) {
  let rel;
  try { rel = decodeURIComponent(pathname); } catch { return null; }
  if (rel.includes('\0')) return null;
  let file = join(root, rel);
  try {
    file = await realpath(file);
    if (file !== root && !file.startsWith(root + sep)) return null;
    let info = await stat(file);
    if (info.isDirectory()) {
      file = join(file, 'index.html');
      file = await realpath(file);
      if (!file.startsWith(root + sep)) return null;
      info = await stat(file);
    }
    return info.isFile() ? { file, size: info.size } : null;
  } catch { return null; }
}

function send(req, res, status, found) {
  const type = types[extname(found.file).toLowerCase()] || 'application/octet-stream';
  res.writeHead(status, {
    'content-type': type, 'content-length': found.size, 'x-content-type-options': 'nosniff',
    'cache-control': type.startsWith('text/html') ? 'no-cache' : 'public, max-age=300',
  });
  if (req.method === 'HEAD') return res.end();
  createReadStream(found.file).pipe(res);
}

createServer(async (req, res) => {
  if (req.method !== 'GET' && req.method !== 'HEAD') {
    res.writeHead(405, { allow: 'GET, HEAD' });
    return res.end();
  }
  const { pathname } = new URL(req.url, 'http://local');
  const found = await resolve(pathname);
  if (found) return send(req, res, 200, found);
  // Single-page apps route in the browser: unknown paths that want HTML get index.html.
  if (config.spa && (req.headers.accept || '').includes('text/html')) {
    const index = await resolve('/index.html');
    if (index) return send(req, res, 200, index);
  }
  const notFound = await resolve('/404.html');
  if (notFound) return send(req, res, 404, notFound);
  res.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
  res.end('Not found\n');
}).listen(Number(process.env.PORT || 3000), '0.0.0.0');
