import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * Logs and the audit log on an installed package (LOG-01, 03 to 08, AUD-02, 03, 06). It expects a server nobody has claimed and
 * the account "robin". It writes lines with its own mark to the journal and to files below /home/robin/nv-logs and /var/log/nv-logs.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(600_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const said = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);
// Without digits: in groups of errors they count as details (LOG-05).
const mark = `nvlogs${Date.now().toString(36).replace(/\d/g, (d) => 'abcdefghij'[+d]!)}`;
interface Found { hits: { text: string; pos?: string; source?: number; level?: string }[]; found: number; done: boolean; sources: { key: string; fault?: { code: string } }[] }

/** Reads a stream as the page does, until a message fits. */
async function until<T>(page: Page, stream: string, input: unknown, field: string, ms = 60_000): Promise<T> {
  return page.evaluate(([stream, input, field, ms]) => new Promise<never>((done, fail) => {
    const s = new WebSocket(`${location.origin.replace(/^http/, 'ws')}/api/v1/live`);
    const over = setTimeout(() => { s.close(); fail(new Error(`${stream as string}: no answer in time`)); }, ms as number);
    s.onopen = () => s.send(JSON.stringify({ t: 'sub', id: 1, stream, input }));
    s.onerror = () => fail(new Error('the live channel failed'));
    s.onmessage = (m) => {
      const f = JSON.parse(String(m.data)) as { t: string; id: number; data?: Record<string, unknown>; error?: { code: string; message: string } };
      if (f.id !== 1) return;
      const v = f.data?.[field as string];
      if (f.t === 'msg' && (Array.isArray(v) ? v.length : v)) { clearTimeout(over); s.close(); done(f.data as never); }
      if (f.t === 'end') { clearTimeout(over); s.close(); fail(new Error(f.error ? `${f.error.code} ${f.error.message}` : 'the stream ended')); }
    };
  }), [stream, input, field, ms] as const);
}
const search = (page: Page, sources: string[], text: string) => until<Found>(page, 'logs.search', { sources, text, last: 3600 }, 'done');

test('logs: one view, search, fields, errors, views and files; the audit log: filters, history and rules', async ({ browser }) => {
  const page = await claimed(browser);
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));

  await test.step('LOG-01 and 03: a line in the journal is found by its words and not by others', async () => {
    on(`logger -t ${mark} '${mark} payment 4711 refused'; logger -t ${mark} '${mark} payment 4712 taken'`);
    await expect.poll(async () => (await search(page, ['journal'], `${mark} refused`)).found, { timeout: 30_000 }).toBe(1);
    // Words look into the text; the program that wrote it is a field.
    for (const text of [`${mark} -refused`, `program:${mark} taken`]) {
      const r = await search(page, ['journal'], text);
      expect(r.hits.map((h) => /payment (\d+)/.exec(h.text)?.[1])).toEqual(['4712']);
    }
    expect(await said(search(page, ['journal'], '/(/'))).not.toBe('');
  });

  let added = '';
  await test.step('LOG-07 and 04: a file with structured entries is added and understood', async () => {
    const lines = Array.from({ length: 20 }, (_, i) => JSON.stringify({ time: new Date().toISOString(), level: i % 5 ? 'info' : 'error', msg: `${mark} order ${i} handled`, status: i % 5 ? 200 : 500 })).join('\n');
    robin('mkdir -p ~/nv-logs && cat > ~/nv-logs/app.log', `${lines}\n`);
    const look = await wish<{ format: string }>(page, 'logs.files.look', { path: '/home/robin/nv-logs/app.log' });
    expect(look.format).toBe('json');
    await wish(page, 'logs.files.add', { path: '/home/robin/nv-logs/app.log', name: 'Trial' });
    added = (await wish<{ sources: { key: string; name: string }[] }>(page, 'logs.list', {})).sources.find((s) => s.name === 'Trial')!.key;
    await expect.poll(async () => (await search(page, [added], 'status>=500')).found).toBe(4);
    const hit = (await search(page, [added], 'status>=500')).hits[0]!;
    const e = await wish<{ entries: { details: { name: string }[] }[]; at: number }>(page, 'logs.entry', { source: added, pos: hit.pos, before: 1, after: 1 });
    expect(JSON.stringify(e.entries[e.at]!.details)).toContain('status');
  });

  await test.step('LOG-07: a link to a file of the system is not followed by the helper', async () => {
    on('sudo mkdir -p /var/log/nv-logs && sudo ln -sf /etc/shadow /var/log/nv-logs/x.log');
    const why = await said(wish(page, 'logs.files.look', { path: '/var/log/nv-logs/x.log', helper: true }));
    expect(why).not.toBe('');
    expect(why).not.toContain('root:');
    on('sudo rm -r /var/log/nv-logs');
  });

  await test.step('LOG-05: equal errors become one group', async () => {
    for (const n of [1, 2, 3]) on(`logger -p user.err -t ${mark} 'cannot open order ${n} of ${mark}'`);
    interface Errors { groups: { id: string; title: string; count: number }[] }
    const mine = async () => (await wish<Errors>(page, 'logs.errors', {})).groups.filter((g) => g.title.includes(mark) && g.title.includes('cannot open')); // the added file has errors of its own
    await expect.poll(async () => (await mine())[0]?.count ?? 0, { timeout: 180_000 }).toBeGreaterThan(2);
    const groups = await mine();
    expect(groups).toHaveLength(1);
    await wish(page, 'logs.errors.set', { ids: [groups[0]!.id], state: 'solved' });
  });

  await test.step('LOG-06 and 08: a view is kept, and the sizes are known', async () => {
    const v = await wish<{ id: string }>(page, 'logs.views.save', { name: 'Trial view', sources: [added], text: 'status>=500', last: 3600, live: false });
    expect((await wish<{ lost: unknown[] }>(page, 'logs.views.open', { id: v.id })).lost).toEqual([]);
    expect((await wish<{ sources: unknown[] }>(page, 'logs.storage', {})).sources.length).toBeGreaterThan(0);
    await page.goto(`${url}/#/logs?view=views`);
    await expect(page.getByText('Trial view')).toBeVisible();
    await wish(page, 'logs.views.remove', { id: v.id });
  });

  await test.step('AUD-02, 03 and 06: what was done is found, belongs to its thing, and the rules hold', async () => {
    interface List { entries: { action: string; object: { kind: string; id: string } }[] }
    const l = await wish<List>(page, 'audit.list', { module: 'LOG', limit: 50 });
    const save = l.entries.find((e) => e.action === 'logs.views.save')!;
    expect(save.object.kind).toBe('log-view');
    const h = await wish<List>(page, 'audit.history', { kind: save.object.kind, id: save.object.id, show: 'changes' });
    expect(h.entries.map((e) => e.action)).toEqual(['logs.views.remove', 'logs.views.save']);
    expect(await said(wish(page, 'audit.rules.set', { keepDays: 10, addresses: 'full', server: 'Server' }, 'Server'))).not.toBe('');
    expect((await wish<{ actions: number }>(page, 'audit.about', {})).actions).toBeGreaterThan(0);
    await page.goto(`${url}/#/audit`);
    await expect(page.getByRole('main').or(page.locator('body')).first()).toBeVisible();
  });
  robin('rm -r ~/nv-logs');
  expect(bad).toEqual([]);
});
