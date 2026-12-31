import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Databases on an installed package: the real broker and helper install them, the data role speaks with them, and a
 * plan copies them and brings them back. It expects a server nobody has claimed, the account "robin", a container
 * engine, and a second disk at /mnt/backup. NOVA_DATABASES chooses: "container:postgresql service:mariadb …"
 */
const wanted = (process.env['NOVA_DATABASES'] ?? 'container:postgresql container:mariadb service:postgresql service:mariadb').split(' ').map((x) => x.split(':') as ['container' | 'service', string]);

type Cell = string | null | { text: string };
interface Msg { rows?: Cell[][]; open?: object; failed?: { code: string; message: string; detail?: string }; done?: { rows: number; affected: number } }

/** Runs statements in a window of their own, as the page does, and keeps the changes. */
async function query(page: Page, connection: string, text: string): Promise<Cell[][]> {
  const window = `t${Math.random().toString(36).slice(2, 12)}`;
  const all = await page.evaluate(([input]) => new Promise<Msg[]>((done, fail) => {
    const out: Msg[] = [];
    const s = new WebSocket(`${location.origin.replace(/^http/, 'ws')}/api/v1/live`);
    s.onopen = () => s.send(JSON.stringify({ t: 'sub', id: 1, stream: 'databases.query', input }));
    s.onerror = () => fail(new Error('the live channel failed'));
    s.onmessage = (m) => {
      const f = JSON.parse(String(m.data)) as { t: string; id: number; data?: Msg; error?: { code: string; message: string } };
      if (f.id !== 1) return;
      if (f.t === 'msg' && f.data) out.push(f.data);
      if (f.t !== 'end') return;
      s.close();
      if (f.error) fail(new Error(`${f.error.code} ${f.error.message}`)); else done(out);
    };
  }), [{ connection, window, text }] as const);
  const bad = all.find((m) => m.failed)?.failed;
  if (bad) throw new Error(`${text.slice(0, 80)}: ${bad.code} ${bad.message} ${bad.detail ?? ''}`);
  if (all.some((m) => m.open)) await wish(page, 'databases.step', { connection, window, keep: true });
  await wish(page, 'databases.window.close', { window });
  return all.flatMap((m) => m.rows ?? []);
}

interface Connection { id: string; name: string; state: string; bytes: number; load?: { connections: number; max: number }; lastBackup?: string; copied: boolean }
interface Restored { id: string; other: string; state: string; connection?: string; notes: string[] }

test.use({ actionTimeout: 20_000 });
test('databases are installed, used, copied, brought back and removed', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(540_000);
  const page = await claimed(browser);
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));
  page.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && bad.push(m.text().slice(0, 500)));
  const spent = (since: number) => `${((Date.now() - since) / 1000).toFixed(1)} s`;

  const offer = await wish<{ engine?: string; kinds: { kind: string; versions: { version: string; ending: boolean }[] }[]; service: string[] }>(page, 'databases.offer', {});
  console.log(`engine ${offer.engine}, services ${offer.service.join(' ')}`);
  await wish(page, 'backups.target.set', { name: 'Second disk', place: { kind: 'folder', folder: '/mnt/backup' } }, 'Second disk');
  const targets = (await wish<{ targets: { id: string }[] }>(page, 'backups.overview', {})).targets;
  const made = await wish<{ words: string[]; ask: number[] }>(page, 'backups.key.make', {}, 'Backup key');
  await wish(page, 'backups.key.confirm', { words: Object.fromEntries(made.ask.map((n) => [n, made.words[n - 1]])) });
  const plan = (await wish<{ plan: { id: string } }>(page, 'backups.plan.set', { name: 'All', everything: true, records: true, targets: targets.map((t) => t.id), later: true })).plan.id;

  for (const [how, kind] of wanted) {
    await test.step(`${how} ${kind}`, async () => {
      const name = `shop-${how}-${kind}`.slice(0, 40);
      const versions = offer.kinds.find((k) => k.kind === kind)!.versions;
      let since = Date.now();
      const { connection, installed, notes } = await job<{ connection: string; installed: string; notes: string[] }>(page, 'databases.install', { kind, version: (versions.find((v) => !v.ending) ?? versions[0]!).version, how, name, size: 'small', extensions: kind === 'postgresql' ? ['pg_trgm'] : [], label: 'test' });
      console.log(`${name}: installed in ${spent(since)} ${JSON.stringify(notes)}`);
      expect(notes).toEqual([]);
      const text = kind === 'postgresql' ? 'text' : 'varchar(200)';
      await query(page, connection, `CREATE TABLE goods(id int PRIMARY KEY, name ${text}, price decimal(10,2))`);
      await query(page, connection, `INSERT INTO goods VALUES ${Array.from({ length: 500 }, (_, i) => `(${i + 1}, 'thing ü ${i + 1}', ${i}.50)`).join(',')}`);
      await query(page, connection, 'CREATE VIEW cheap AS SELECT * FROM goods WHERE price < 10');
      const count = async (id = connection) => Number((await query(page, id, 'SELECT count(*) FROM goods'))[0]![0]);
      expect(await count()).toBe(500);

      since = Date.now();
      const copy = await job<{ id: string; state: string; parts: { kind: string; id: string; error?: unknown }[] }>(page, 'backups.run', { plan });
      expect(copy.state, JSON.stringify(copy)).toBe('complete');
      expect(copy.parts.some((p) => p.kind === 'database'), JSON.stringify(copy.parts)).toBe(true);
      const tried = await job<{ ok: boolean }>(page, 'backups.test', { plan });
      expect(tried.ok, JSON.stringify(tried)).toBe(true);
      console.log(`${name}: copied and tested in ${spent(since)}`);

      await query(page, connection, 'DELETE FROM goods WHERE id BETWEEN 100 AND 102');
      await query(page, connection, "UPDATE goods SET name = 'wrong' WHERE id = 7");
      const copies = await wish<{ name: string; ways: string[]; copies: { copy: string }[] }>(page, 'backups.database.copies', { connection });
      const from = { connection, name: copies.name, copy: copies.copies[0]!.copy };
      since = Date.now();
      const { restored } = await job<{ restored: Restored }>(page, 'backups.database.restore', { ...from, how: 'beside' }, copies.name);
      console.log(`${name}: restored beside as ${restored.other} in ${spent(since)} ${JSON.stringify(restored.notes)}`);
      expect(await count(restored.connection)).toBe(500);
      const compared = await wish<{ tables: { name: string; then: number; now: number }[] }>(page, 'backups.database.compare', { restored: restored.id });
      expect(compared.tables.find((t) => t.name === 'goods')).toMatchObject({ then: 500, now: 497 });
      const schema = kind === 'postgresql' ? 'public' : '';
      const rows = await wish<{ rows: object[]; changed: object[] }>(page, 'backups.database.rows', { restored: restored.id, schema, table: 'goods' });
      expect([rows.rows.length, rows.changed.length]).toEqual([3, 1]);
      await job(page, 'backups.database.bring', { restored: restored.id, name: copies.name, schema, table: 'goods', what: 'all' }, copies.name);
      expect(await count()).toBe(500);
      await query(page, connection, 'DELETE FROM goods WHERE id > 400');
      const swapped = await wish<Restored>(page, 'backups.database.exchange', { restored: restored.id, name: copies.name, to: 'restored' }, copies.name);
      expect(swapped.state).toBe('exchanged');
      expect(await count()).toBe(500);
      expect((await query(page, connection, 'SELECT count(*) FROM cheap'))[0]![0]).toBe('10');
      await wish(page, 'backups.database.exchange', { restored: restored.id, name: copies.name, to: 'original' }, copies.name);
      expect(await count()).toBe(400);

      const { pass } = await wish<{ pass: string }>(page, 'backups.database.file', from, copies.name);
      const [file] = await Promise.all([page.waitForEvent('download'), page.evaluate((p) => { const a = document.createElement('a'); a.href = `/api/v1/down/backups.database.fetch?input=${encodeURIComponent(JSON.stringify({ pass: p }))}`; a.download = ''; document.body.append(a); a.click(); a.remove(); }, pass)]);
      const bytes = readFileSync(await file.path());
      expect(bytes.subarray(0, 5).toString() === 'PGDMP' || bytes.includes('-- Dump completed'), file.suggestedFilename()).toBe(true);
      console.log(`${name}: file ${file.suggestedFilename()} ${bytes.length} bytes`);

      // Every page of the window has to stand on answers of the real server.
      await wish(page, 'databases.health', { connection, hours: 24 });
      const seen = (await wish<{ connections: Connection[] }>(page, 'databases.overview', {})).connections.find((c) => c.id === connection)!;
      expect(seen, JSON.stringify(seen)).toMatchObject({ state: 'works', copied: true, load: expect.anything() as unknown });
      expect(seen.lastBackup).toBeTruthy();
      for (const at of ['', ...['tables', 'queries', 'health', 'activity', 'accounts', 'home', 'copies', 'settings'].map((x) => `db=${connection}&tab=${x}`), `db=${connection}&tab=tables&table=goods&schema=${schema}`]) {
        await page.goto('about:blank');
        await page.goto(`${url}/#/databases?${at}`);
        const win = page.getByRole('region', { name: at.startsWith('db') ? `Databases: ${name}` : 'Databases', exact: true }).last();
        await expect(win.getByText(at.startsWith('db') ? name : 'Connected').first(), at).toBeVisible();
        await page.waitForTimeout(700);
        await page.screenshot({ path: `test-results/databases-${name}-${/tab=(\w+)/.exec(at)?.[1] ?? 'all'}${at.includes('table=') ? '-goods' : ''}.png` });
        expect(await win.getByText(/Something went wrong|ran into a problem/).count(), at).toBe(0);
      }

      await wish(page, 'backups.database.discard', { restored: restored.id, name: copies.name }, copies.name);
      const left = await wish<{ data: boolean }>(page, 'databases.remove', { connection, name, data: true }, name);
      expect(left.data).toBe(true);
      const after = await wish<{ connections: Connection[]; left: object[] }>(page, 'databases.overview', {});
      expect([after.connections.length, after.left.length]).toEqual([0, 0]);
      expect(installed).toBeTruthy();
    });
  }
  console.log(on('systemctl show nova-core nova-data nova-helper nova-broker -p Id -p MemoryPeak; sudo journalctl -u "nova-*" -p warning --since -10min --no-pager | tail -20; sudo docker ps -a --format "{{.Names}}"; sudo docker volume ls -q; dpkg -l | grep -cE "^ii  (postgresql|mariadb)"; true'));
  expect(bad).toEqual([]);
});
