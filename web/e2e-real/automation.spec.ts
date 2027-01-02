import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * AUT-01, 02, 03, 07, 08 and RBK-01, 02 on an installed package. It expects a server nobody has claimed, the account "robin" and cron.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(900_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const code = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);
const limits = { seconds: 3600, retries: 0, repeatable: false, overlap: 'skip', priority: 'low', keepDays: 7, keepMb: 5 };
interface View { id: string; name: string; next?: string }
interface Run { id: string; state: string; code?: number; last: string[] }
interface Tables { tables: { kind: string; print?: string; jobs: { line: number; text: string; adopt: boolean }[] }[] }

test('schedules run without a browser, survive a restart of NOVA and keep their limits', async ({ browser }) => {
  const page = await claimed(browser);
  const save = (name: string, command: string, x: object = {}, when = 'every day at 03:00') =>
    wish<View>(page, 'automation.save', { name, what: { kind: 'command', command, vars: [] }, when, zone: 'UTC', spread: 0, missed: 'once', limits: { ...limits, ...x } });
  interface Begun { id: string; run: string } // a run is asked for together with its schedule
  const start = async (v: View): Promise<Begun> => ({ id: v.id, run: (await wish<{ run: string }>(page, 'automation.run', { id: v.id, name: v.name, as: 'real' }, v.name)).run });
  const run = (r: Begun) => wish<Run>(page, 'automation.runs.get', r);
  const ended = (r: Begun, state: string) => expect.poll(async () => (await run(r)).state, { timeout: 60_000 }).toBe(state);

  // AUT-01: by the clock, as the account of the person.
  const clock = await save('nv-clock', 'id -un > ~/nv-clock.txt', {}, '* * * * *');
  await expect.poll(() => robin('cat ~/nv-clock.txt 2>/dev/null || true').trim(), { timeout: 90_000 }).toBe('robin');
  await wish(page, 'automation.remove', { id: clock.id, name: clock.name });

  // AUT-08 and AUT-03: by hand, with its output; and what runs survives a restart of Core and worker.
  const long = await save('nv-long', 'echo began; sleep 20; echo finished');
  const one = await start(long);
  await expect.poll(async () => (await run(one)).state, { timeout: 20_000 }).toBe('running');
  on('sudo systemctl restart nova-core');
  await expect.poll(async () => code(wish(page, 'automation.list', {})), { timeout: 60_000 }).toBe('');
  await ended(one, 'succeeded');
  expect((await run(one)).last.join('\n')).toContain('finished');

  // AUT-07: the time limit ends all programs of the run.
  const slow = await save('nv-slow', 'sleep 7654 & sleep 7654', { seconds: 60 });
  const two = await start(slow);
  await expect.poll(async () => (await run(two)).state, { timeout: 120_000 }).toBe('failed');
  expect(robin('pgrep -fx "sleep 7654" || true').trim()).toBe('');

  // AUT-02: a line of cron is taken over, never runs twice, and goes back as it was.
  const line = '30 2 * * * /bin/echo nv-old >/dev/null 2>&1';
  robin('crontab -', `# mine\n${line}\n`);
  const t = (await wish<Tables>(page, 'automation.tables', {})).tables.find((x) => x.jobs.some((j) => j.text.includes('nv-old')))!;
  const j = t.jobs.find((x) => x.text.includes('nv-old'))!;
  const taken = await wish<View>(page, 'automation.adopt', { print: t.print, line: j.line, name: 'nv-old', collect: true });
  const active = () => robin('crontab -l').split('\n').filter((l) => l.trim() && !l.startsWith('#'));
  expect(active()).toEqual([]);
  await wish(page, 'automation.give-back', { id: taken.id, name: 'nv-old' });
  expect(active()).toEqual([line]);
  robin('crontab -r');

  // RBK-01: a secret in a command is never stored in it.
  const body = { name: 'nv say', purpose: 'Trial', command: 'echo {{word}} password=hunter2trial', blanks: [{ name: 'word', kind: 'text' }], visible: 'me' };
  expect(await code(wish(page, 'snippets.save', body))).toContain('RBK-01-E1');
  const s = await wish<{ id: string }>(page, 'snippets.save', { ...body, command: 'echo {{word}}' });
  // RBK-02: the value is text and nothing else, and only the line that was seen runs.
  const values = { word: "it's; touch ~/nv-hacked $(id)" };
  const f = await wish<{ filled: { line: string }; mark: string }>(page, 'snippets.fill', { id: s.id, values });
  expect(await code(wish(page, 'snippets.run', { id: s.id, values: { word: 'other' }, mark: f.mark, place: 'background' }))).toContain('RBK-LOOK');
  const r = await wish<{ run: string; job: { id: string } }>(page, 'snippets.run', { id: s.id, values, mark: f.mark, place: 'background' });
  const log = async () => (await wish<{ state: string; log: string[] }>(page, 'jobs.get', { id: r.job.id }));
  await expect.poll(async () => (await log()).state, { timeout: 30_000 }).toBe('succeeded');
  expect((await log()).log.join('\n')).toContain(values.word);
  expect(robin('ls ~/nv-hacked 2>/dev/null || true').trim()).toBe('');

  await page.goto(`${url}/#/snippets?snippet=${s.id}`);
  await expect(page.getByRole('heading', { name: 'The finished line' })).toBeVisible();
  for (const v of (await wish<{ schedules: View[] }>(page, 'automation.list', {})).schedules) await wish(page, 'automation.remove', { id: v.id, name: v.name });
});
