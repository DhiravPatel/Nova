// First load without a cache: everything index.html needs at once, the desktop and the largest application.
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';

const LIMIT = 900_000;
const dist = join(fileURLToPath(new URL('..', import.meta.url)), 'dist');
if (!existsSync(join(dist, '.vite/manifest.json'))) {
  console.error('Run "npm run build" first.');
  process.exit(1);
}
const manifest = JSON.parse(readFileSync(join(dist, '.vite/manifest.json'), 'utf8'));
// Fonts are compressed already.
const size = (f) => (f.endsWith('.woff2') ? readFileSync(join(dist, f)).length : gzipSync(readFileSync(join(dist, f)), { level: 9 }).length);
const files = (key, seen = new Set()) => {
  if (seen.has(key)) return [];
  seen.add(key);
  const m = manifest[key];
  return [m.file, ...(m.css ?? []), ...(m.imports ?? []).flatMap((k) => files(k, seen))];
};
const sum = (l) => [...new Set(l)].reduce((n, f) => n + size(f), 0);
const start = files('index.html');
// Browsers load only the character sets that appear; the page itself is Latin.
const fonts = readdirSync(join(dist, 'assets')).filter((f) => /latin-wght-normal.*\.woff2$/.test(f)).map((f) => `assets/${f}`);
const base = sum([...start, ...fonts]) + size('index.html');
const apps = Object.entries(manifest).filter(([k, m]) => m.isDynamicEntry && /^src\/apps\/.*\.tsx$/.test(k)).map(([k]) => {
  const own = files(k).filter((f) => !start.includes(f));
  return { name: k.replace('src/apps/', ''), bytes: sum(own) };
}).sort((a, b) => b.bytes - a.bytes);

const kb = (n) => `${(n / 1000).toFixed(1)} KB`;
console.log(`Desktop and fonts   ${kb(base)}`);
for (const a of apps) console.log(`+ ${a.name.padEnd(17)} ${kb(a.bytes)}`);
const total = base + (apps[0]?.bytes ?? 0);
console.log(`First load          ${kb(total)} of ${kb(LIMIT)}`);

let bad = total > LIMIT;
const text = readdirSync(join(dist, 'assets')).filter((f) => f.endsWith('.js')).map((f) => readFileSync(join(dist, 'assets', f), 'utf8')).join('\n');
if (/The mock does not know|nova\.mock\./.test(text)) {
  console.error('The mock is part of the build.');
  bad = true;
}
const html = readFileSync(join(dist, 'index.html'), 'utf8');
if (/<script(?![^>]*\bsrc=)[^>]*>|\son\w+=|https?:\/\/(?!www\.w3\.org)/.test(html)) {
  console.error('index.html contains an inline script or a foreign address.');
  bad = true;
}
process.exit(bad ? 1 : 0);
