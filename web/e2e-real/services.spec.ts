import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * SVC-03, 04, 05, 06, 07, 09 and the look of SVC-13 on an installed package. It expects a server nobody has claimed and the account
 * "robin". The server is never restarted here: that is a step for a person.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(600_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const code = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);
const show = (unit: string, what: string) => on(`systemctl show -p ${what} --value ${unit}`).trim();
interface Settings { text: string; print: string; form: { name: string; value: string }[]; versions: unknown[] }

// Both parts need the same Owner: a server can be claimed only once.
test.describe.configure({ mode: 'serial' });
let page: Page;
// A service outlives NOVA (SVC-R1), so a trial that broke off leaves its own behind.
const tidy = () => on(`sudo sh -c 'systemctl disable --now nova-own-nv-tick.service 2>/dev/null; rm -rf /etc/systemd/system/nova-own-nv-tick.* /etc/systemd/system/*.wants/nova-own-nv-tick.service; systemctl daemon-reload; systemctl reset-failed nova-own-nv-tick.service 2>/dev/null; true'`);
test.beforeAll(async ({ browser }) => { tidy(); page = await claimed(browser); });
test.afterAll(() => { tidy(); });

test('a program becomes a service, is changed, fails, is explained and removed', async () => {
  robin('mkdir -p ~/nv-svc && cat > ~/nv-svc/tick.sh && chmod +x ~/nv-svc/tick.sh', '#!/bin/sh\nwhile :; do echo tick; sleep 2; done\n');

  // SVC-05: tried first, then made, with the protection that was chosen.
  const program = { command: '/home/robin/nv-svc/tick.sh', dir: '/home/robin/nv-svc' };
  await job(page, 'services.try', program);
  await job(page, 'services.create', { ...program, name: 'nv-tick', title: 'Tick', kind: 'person', restart: 'on-failure', protect: 'basic' }, 'nv-tick');
  const unit = on('systemctl list-units --all --no-legend --plain "*nv-tick.service"').split(' ')[0]!;
  expect(unit).toContain('nv-tick.service');
  expect(show(unit, 'ActiveState')).toBe('active');
  expect(show(unit, 'User')).toBe('robin');
  expect(show(unit, 'NoNewPrivileges')).toBe('yes');
  const name = unit.replace(/\.service$/, '');

  // SVC-03: how it starts is changed, and the service itself goes on.
  const pid = show(unit, 'MainPID');
  await wish(page, 'services.start-mode', { unit, mode: 'needed' });
  expect(on(`systemctl is-enabled ${unit} || true`).trim()).toBe('disabled');
  await wish(page, 'services.start-mode', { unit, mode: 'server' });
  expect(on(`systemctl is-enabled ${unit}`).trim()).toBe('enabled');
  expect(show(unit, 'MainPID')).toBe(pid);

  // SVC-06: an addition beside the original, and a fault is refused before anything changes.
  const s = await wish<Settings>(page, 'services.settings', { unit });
  await wish(page, 'services.settings.set', { unit, values: { MemoryMax: '64M' }, seen: s.print }, name);
  await expect.poll(() => show(unit, 'MemoryMax')).toBe(String(64 << 20));
  const now = await wish<Settings>(page, 'services.settings', { unit });
  expect(await code(wish(page, 'services.settings.set', { unit, text: '[Service]\nUser=root\n', seen: now.print }, name))).not.toBe('');
  expect(await code(wish(page, 'services.settings.set', { unit, values: { MemoryMax: '32M' }, seen: s.print }, name))).not.toBe('');
  expect(show(unit, 'User')).toBe('robin');

  // SVC-04 and SVC-07: the cause of a failure in plain words.
  robin('rm ~/nv-svc/tick.sh');
  on(`sudo systemctl restart ${unit} || true`);
  // Until the five attempts with growing pauses are used up, it is starting and has not failed: about a minute.
  await expect.poll(async () => JSON.stringify(await wish(page, 'services.failures', {})), { timeout: 180_000 }).toContain(unit);
  await wish(page, 'services.explain', { unit });
  await page.goto(`${url}/#/services?unit=${encodeURIComponent(unit)}`);
  await expect(page.getByText('nv-tick').first()).toBeVisible();

  await wish(page, 'services.remove', { unit }, name);
  expect(on(`systemctl cat ${unit} 2>&1 || true`)).toContain('No files found');
});

test('timers of the system get other times as an addition, and the original back; a restart is only looked at', async () => {
  const unit = 'nv-clock.timer';
  on(`sudo sh -c 'cat > /etc/systemd/system/nv-clock.service; printf "[Timer]\\nOnCalendar=*-*-* 03:00:00\\n[Install]\\nWantedBy=timers.target\\n" > /etc/systemd/system/${unit}; systemctl daemon-reload; systemctl enable --now ${unit}'`, '[Service]\nType=oneshot\nExecStart=/bin/true\n');
  try {
    const at = () => on(`systemctl cat ${unit}`);
    const original = on(`cat /etc/systemd/system/${unit}`);
    await wish(page, 'services.timers.set', { unit, when: 'every day at 05:30' });
    expect(at()).toMatch(/OnCalendar=.*0?5:30/);
    expect(on(`cat /etc/systemd/system/${unit}`)).toBe(original);
    await wish(page, 'services.timers.pause', { unit, on: false });
    expect(show(unit, 'ActiveState')).toBe('inactive');
    await wish(page, 'services.timers.pause', { unit, on: true });
    expect(show(unit, 'ActiveState')).toBe('active');
    await wish(page, 'services.timers.set', { unit, reset: true });
    expect(at()).not.toMatch(/5:30/);
    const look = await wish<object>(page, 'server.power.look', {});
    expect(Object.keys(look).length).toBeGreaterThan(0);
    expect(await code(wish(page, 'server.power.set', { server: 'wrong name', action: 'restart', when: 'now', reason: 'trial' }, 'wrong name'))).not.toBe('');
  } finally {
    on(`sudo sh -c 'systemctl disable --now ${unit}; rm -rf /etc/systemd/system/nv-clock.* /etc/systemd/system/*.wants/${unit}; systemctl daemon-reload'`);
  }
});
