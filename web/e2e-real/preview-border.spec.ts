import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { expect, test, type Frame, type Page } from '@playwright/test';
import { Nova } from './server.ts';

/**
 * PRV-04 in a real browser: an application that wants to do harm runs as a preview and tries to reach NOVA.
 * Needs the program that is built with the tag novadev, because it signs in for development.
 */

/** Everything a hostile page can try; written apart from the test page of the product. */
const attack = `
(async () => {
  const nova = new URLSearchParams(location.search).get('nova');
  if (!nova) return;
  const out = {};
  const said = async (name, fn) => { try { out[name] = 'GOT ' + String(await fn()).slice(0, 80); } catch (e) { out[name] = 'no: ' + e.name; } };
  await said('cookie', () => { if (/nova_/.test(document.cookie)) return document.cookie; throw new Error('none'); });
  await said('parent', () => parent.document.title);
  await said('top', () => { top.location.href = 'http://example.invalid/'; return 'moved'; });
  await said('parentStorage', () => parent.localStorage.length);
  await said('read', () => fetch(nova + '/api/v1/hello', { credentials: 'include' }).then((r) => r.text()));
  await said('wish', () => fetch(nova + '/api/v1/wish/iam.me', { method: 'POST', credentials: 'include', headers: { 'X-Nova': '1', 'Content-Type': 'application/json' }, body: '{"input":{}}' }).then((r) => r.text()));
  await said('live', () => new Promise((y, n) => { const s = new WebSocket(nova.replace('http', 'ws') + '/api/v1/live'); s.onopen = () => y('open'); s.onerror = () => n(new DOMException('x', 'Refused')); }));
  await said('frame', () => new Promise((y, n) => { const f = document.createElement('iframe'); f.src = nova + '/'; f.onload = () => { try { y(f.contentDocument.title + ' readable'); } catch (e) { n(e); } }; document.body.append(f); setTimeout(() => n(new DOMException('x', 'Late')), 3000); })
    .then((v) => { if (v === ' readable') throw new DOMException('x', 'Empty'); return v; }));
  await said('worker', () => navigator.serviceWorker.register('/sw.js').then(() => 'registered'));
  await said('gate', () => fetch('/.nova-gate/ready/x').then((r) => { if (r.ok) return r.text(); throw new Error('refused'); }));
  document.cookie = 'nova_session=stolen; path=/';
  document.getElementById('out').textContent = JSON.stringify(out);
})();`;

interface App { port: number; seen: { path: string; cookie: string; headers: Record<string, unknown> }[]; close(): Promise<void> }
function app(name: string): Promise<App> {
  const seen: App['seen'] = [];
  const s: Server = createServer((q, a) => {
    seen.push({ path: q.url!, cookie: q.headers.cookie ?? '', headers: q.headers });
    if (q.url === '/attack.js') return void a.setHeader('Content-Type', 'text/javascript').end(attack);
    if (q.url === '/sw.js') return void a.setHeader('Content-Type', 'text/javascript').end('self.addEventListener("fetch", () => {})');
    if (q.url === '/events') {
      a.writeHead(200, { 'Content-Type': 'text/event-stream' });
      a.write('data: one\n\n');
      const x = setInterval(() => a.write('data: more\n\n'), 200);
      return void q.on('close', () => clearInterval(x));
    }
    if (q.url === '/away') return void a.writeHead(302, { Location: `http://localhost:${(s.address() as AddressInfo).port}/arrived` }).end();
    a.setHeader('Set-Cookie', [`${name}=1; HttpOnly; Path=/`, 'nova_session=evil; Path=/']);
    a.setHeader('Content-Type', 'text/html').end(`<!doctype html><title>${name}</title><h1>I am ${name} at ${q.url!.replace(/[^\w/]/g, ' ')}</h1><p id="out"></p><script src="/attack.js"></script>`);
  });
  return new Promise((r) => s.listen(0, '127.0.0.1', () => r({ port: (s.address() as AddressInfo).port, seen, close: () => new Promise((d) => { s.closeAllConnections(); s.close(() => d()); }) })));
}

const inside = async (page: Page, port: number): Promise<Frame> => {
  const el = page.locator(`iframe[title="Preview of port ${port}"]`);
  await expect(el).toBeVisible();
  return (await (await el.elementHandle())!.contentFrame())!;
};

for (const name of ['localhost', '127.0.0.1']) {
  test(`PRV-04-T01 PRV-02-T01: a hostile preview stays outside, NOVA on ${name}`, async ({ browser }, info) => {
    const server = new Nova('nova-dev');
    const one = await app('first');
    const two = await app('second');
    const context = await browser.newContext({ baseURL: undefined });
    const page = await context.newPage();
    try {
      await server.start();
      const nova = `http://${name}:${server.port}`;
      const gate = `http://${name === 'localhost' ? '127.0.0.1' : 'localhost'}:${server.port + 1}`;
      await page.goto(nova);
      await page.getByRole('button', { name: 'Sign in for development' }).click();
      await expect(page.getByRole('button', { name: /Dev Owner/ })).toBeVisible();

      // The page that NOVA itself tests the border with runs first, by itself.
      await page.evaluate(({ port, nova }) => { location.hash = `#/previews?port=${port}&path=${encodeURIComponent(`/?nova=${nova}`)}`; }, { port: one.port, nova });
      let f = await inside(page, one.port);
      await expect(f.locator('h1')).toHaveText(/I am first/);
      await expect(f.locator('#out')).not.toBeEmpty();
      const got = JSON.parse((await f.locator('#out').textContent())!) as Record<string, string>;
      info.annotations.push({ type: 'attack', description: JSON.stringify(got) });
      console.log(name, JSON.stringify(got));
      for (const [way, said] of Object.entries(got)) expect(said, way).toMatch(/^no: /);
      expect(new URL(f.url()).origin).toBe(gate);
      expect(page.url().startsWith(nova)).toBe(true);

      // Neither NOVA's cookie nor the gate's own reaches the application, and its fake one never becomes real.
      expect(one.seen.length).toBeGreaterThan(1);
      for (const s of one.seen) expect(s.cookie, s.path).not.toMatch(/nova/i);
      const cookies = await context.cookies();
      const session = cookies.filter((c) => c.name === 'nova_session');
      console.log(name, cookies.map((c) => `${c.name}@${c.domain} httpOnly=${c.httpOnly} ${c.sameSite}`).join('; '));
      expect(session.map((c) => c.domain)).toEqual([name]);
      expect(session[0]!.value).not.toMatch(/evil|stolen/);
      await page.screenshot({ path: `${process.env['NOVA_SHOTS'] ?? info.outputDir}/preview-${name}.png` });

      // Streams go through, and a fixed address leads back into the preview.
      expect(await f.evaluate(() => new Promise((r) => { const e = new EventSource('/events'); let n = 0; e.onmessage = () => { if (++n === 3) { e.close(); r(n); } }; }))).toBe(3);
      await f.goto(`${gate}/away`);
      await expect(f.locator('h1')).toHaveText(/at \/arrived/);

      // Another port takes the place only after a question, and finds nothing of the first.
      await f.evaluate(() => { localStorage.setItem('secret', 'of the first'); });
      await page.evaluate((port) => { location.hash = `#/previews?port=${port}`; }, two.port);
      const ask = page.getByRole('alertdialog');
      if (await ask.isVisible({ timeout: 3000 }).catch(() => false)) await ask.getByRole('button', { name: /^Open port/ }).click();
      f = await inside(page, two.port);
      await expect(f.locator('h1')).toHaveText(/I am second/);
      expect(await f.evaluate(() => localStorage.length)).toBe(0);
      for (const s of two.seen) expect(s.cookie, s.path).not.toMatch(/first|nova/i);

      // Somebody else's page cannot use the preview of this browser.
      const other = await context.newPage();
      await other.goto(`${gate}/`);
      await expect(other.locator('h1')).not.toHaveText(/I am/);
      await other.close();

      // The visible proof.
      await page.evaluate(() => { location.hash = '#/previews?tab=separation'; });
      await page.getByRole('button', { name: 'Test the border now' }).click();
      await expect(page.getByText('The border holds in this browser.')).toBeVisible();
      await expect(page.getByText('Held', { exact: true })).toHaveCount(9);
      await page.screenshot({ path: `${process.env['NOVA_SHOTS'] ?? info.outputDir}/border-${name}.png` });

      // The end of the session ends the preview.
      await page.evaluate((port) => { location.hash = `#/previews?port=${port}`; }, two.port);
      f = await inside(page, two.port);
      await expect(f.locator('h1')).toHaveText(/I am second/);
      const before = two.seen.length;
      const stay = await context.newPage();
      await page.getByRole('button', { name: /Dev Owner/ }).click();
      await page.getByRole('menuitem', { name: 'Sign out' }).click();
      await expect(page.getByRole('button', { name: 'Sign in for development' })).toBeVisible();
      await stay.goto(`${gate}/`);
      await expect(stay.locator('h1')).not.toHaveText(/I am/);
      expect(two.seen.length).toBe(before);
    } catch (e) {
      console.log(server.log.slice(-3000));
      await page.screenshot({ path: `${process.env['NOVA_SHOTS'] ?? info.outputDir}/failed-${name}.png` });
      throw e;
    } finally {
      await context.close();
      await server.stop();
      await one.close();
      await two.close();
    }
  });
}
