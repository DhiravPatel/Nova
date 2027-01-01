import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * A failed service becomes one alert with a remedy that really works, and own rules, quiet times and floods (ALR-02, 04 to 06, 08).
 * It expects a server nobody has claimed. The sign of life needs a place outside and is tried by hand (ALR-09).
 */
interface Alert { id: string; rule: string; state: string; count?: number; object: { id: string; name?: string } }
interface Step { id: string; action?: string; input?: Record<string, unknown>; may: boolean }
const unit = 'nv-trial.service';

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(600_000);

test('ALR: one trouble, one alert, and a remedy that works', async ({ browser }) => {
  const page = await claimed(browser);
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
    await wish(page, step.action!, step.input, unit);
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
