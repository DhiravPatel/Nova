import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * A failed service becomes one alert with a remedy that really works, and own rules, quiet times and floods (ALR-02, 04 to 06, 08).
 * It expects a server nobody has claimed. The sign of life needs a place outside and is tried by hand (ALR-09).
 */
interface Alert { id: string; rule: string; state: string; count?: number; object: { id: string; name?: string } }
interface Step { id: string; action?: string; input?: Record<string, unknown>; may: boolean }
const unit = 'nv-trial.service';
const box = `docker-${'ab'.repeat(32)}.scope`;

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(900_000);
test.describe.configure({ mode: 'serial' });

// A server can be claimed once, so all trials share the page of its owner.
let page: Page;
test.beforeAll(async ({ browser }) => { page = await claimed(browser); });

test('ALR: one trouble, one alert, and a remedy that works', async () => {
  on(`sudo tee /etc/systemd/system/${unit} >/dev/null && sudo systemctl daemon-reload && sudo systemctl start ${unit}; true`,
    '[Service]\nExecStart=/bin/sh -c "test -e /run/nv-good && exec sleep 1000; exit 3"\n[Install]\nWantedBy=multi-user.target\n');
  try {
    const mine = async () => (await wish<{ open: Alert[] }>(page, 'alerts.overview', {})).open.filter((a) => a.object.id.includes('nv-trial'));
    await expect.poll(async () => (await mine()).length, { timeout: 180_000 }).toBe(1);
    // Failing again and again stays one alert.
    for (let i = 0; i < 20; i++) on(`sudo systemctl reset-failed ${unit}; sudo systemctl start ${unit}; true`);
    await page.waitForTimeout(20_000);
    const open = await mine();
    expect(open).toHaveLength(1);
    const id = open[0]!.id;

    const d = await wish<{ steps: Step[] }>(page, 'alerts.get', { id, view: 'complete' });
    const step = d.steps.find((s) => s.action === 'services.restart')!;
    expect(step.may).toBe(true);
    on('sudo touch /run/nv-good');
    await wish(page, step.action!, step.input, 'nv-trial'); // its name as the page shows it
    await wish(page, 'alerts.step', { id, step: step.id });
    await expect.poll(async () => (await mine()).length, { timeout: 180_000 }).toBe(0);

    const w = await wish<{ id: string }>(page, 'alerts.window.set', { id: '', for: 'server', target: '', from: '', minutes: 30, repeat: '', days: [], zone: '', end: '', hold: false, reason: 'Trial' });
    await wish(page, 'alerts.window.extend', { id: w.id, minutes: 30 });
    await wish(page, 'alerts.window.end', { id: w.id });

    const own = { id: '', name: 'Trial', condition: 'above', value: 'cpu', match: '', threshold: 99, margin: 0, forSeconds: 300, severity: 'warning', missing: 'quiet', explanation: '', first: 'Look at the programs', people: [], channels: [], on: true, anyway: true };
    const rule = await wish<{ id: string }>(page, 'alerts.own.save', own);
    await wish(page, 'alerts.own.remove', { id: rule.id });
    await wish(page, 'alerts.report', {});
  } finally {
    on(`sudo systemctl stop ${unit}; sudo rm -f /etc/systemd/system/${unit} /run/nv-good; sudo systemctl daemon-reload; sudo systemctl reset-failed ${unit} 2>/dev/null; true`);
  }
});

test('ALR: a container near its limit, and no alert is lost by a restart', async () => {
  const open = async () => (await wish<{ open: Alert[] }>(page, 'alerts.overview', {})).open;
  on(`sudo tee /etc/systemd/system/${unit} >/dev/null && sudo systemctl daemon-reload`, '[Service]\nExecStart=/bin/sh -c "exit 3"\n');
  // A passing unit with the name of a container does the same as an engine. 90 MiB and Python itself are 94 percent of 100 MiB; the rule begins at 90.
  on(`sudo systemd-run --quiet --collect --unit nv-trial-box systemd-run --scope --quiet --collect --unit ${box} -p MemoryMax=100M -p MemorySwapMax=0 python3 -c "import time; x=bytearray(90<<20); time.sleep(1500)"`);
  try {
    if ((await wish<{ rules: { id: string }[] }>(page, 'alerts.rules', {})).rules.some((r) => r.id === 'container-near-its-limit')) {
      await expect.poll(async () => (await open()).filter((a) => a.rule === 'container-near-its-limit').length, { timeout: 480_000, intervals: [10_000] }).toBe(1);
    }
    on(`sudo systemctl start ${unit}; true`);
    await expect.poll(async () => (await open()).filter((a) => a.object.id === unit).length, { timeout: 180_000 }).toBe(1);
    const before = await open();
    on('sudo systemctl restart nova-core');
    await expect.poll(async () => (await open().catch(() => [])).map((a) => a.id).sort(), { timeout: 60_000 }).toEqual(before.map((a) => a.id).sort());
  } finally {
    on(`sudo systemctl stop ${box} nv-trial-box 2>/dev/null; sudo rm -f /etc/systemd/system/${unit}; sudo systemctl daemon-reload; sudo systemctl reset-failed ${unit} 2>/dev/null; true`);
  }
});

test('ALR-02 LOG-03: a rule about the logs rings, says no line of them, and ends', async () => {
  const word = 'nv-declined-card';
  const own = { id: '', name: 'Declined cards', condition: 'log', value: '', match: '', search: { sources: ['journal'], text: word }, threshold: 3, margin: 0, forSeconds: 60, severity: 'warning', missing: 'quiet', explanation: '', first: 'Look at the payments', people: [], channels: [], on: true, anyway: true };
  const rule = await wish<{ id: string }>(page, 'alerts.own.save', own);
  const mine = async () => (await wish<{ open: Alert[] }>(page, 'alerts.overview', {})).open.filter((a) => a.rule.includes(rule.id));
  try {
    for (let i = 0; i < 4; i++) on(`logger -t nv-trial '${word} 4711-secret-${i}'`);
    const since = Date.now();
    await expect.poll(async () => (await mine()).length, { timeout: 90_000 }).toBe(1);
    console.log(`an alert from the logs after ${((Date.now() - since) / 1000).toFixed(0)} s`);
    expect(JSON.stringify(await wish(page, 'alerts.get', { id: (await mine())[0]!.id, view: 'complete' }))).not.toContain('4711-secret');
    await expect.poll(async () => (await mine()).length, { timeout: 240_000 }).toBe(0);
  } finally {
    await wish(page, 'alerts.own.remove', { id: rule.id });
  }
});

test('ALR: addresses inside are refused as a way out', async () => {
  const own = on("hostname -I | cut -d' ' -f1").trim();
  for (const host of ['127.0.0.1', '169.254.169.254', '[::1]', '[::ffff:127.0.0.1]', '10.0.0.1', 'localhost', own]) {
    // Either the form refuses it, or the sender does after it has looked at the real address.
    const said = await wish<{ id: string }>(page, 'alerts.channel.save', { id: '', name: 'Trial', kind: 'webhook', severity: 'warning', config: {}, secret: { url: `https://${host}/SECRETPART` } })
      .then((c) => wish(page, 'alerts.channel.test', { id: c.id }).then(() => 'sent', (e: Error) => e.message), (e: Error) => e.message);
    expect(said).not.toBe('sent');
    expect(said).not.toContain('SECRETPART');
  }
  expect(on('sudo journalctl -u "nova-*" --since -10min --no-pager | grep -c SECRETPART; true').trim()).toBe('0');
});
