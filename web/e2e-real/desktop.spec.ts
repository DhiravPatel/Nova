import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * Desktop and settings on an installed package (DSK-05, 06, 10, 16, SET-05, 06, 07, 10).
 * It expects a server nobody has claimed and the account "robin". It changes only settings of NOVA and puts them back.
 */
interface Module { code: string; state: string; memory?: number }
interface Plan { items: { key: string }[]; light: boolean; mark: string }

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(600_000);

test('DSK and SET: the desktop of a person on the real server', async ({ browser }) => {
  const page = await claimed(browser);
  const modules = async () => (await wish<{ modules: Module[] }>(page, 'settings.modules.get', {})).modules;

  await test.step('SET-06 modules: memory is real, and off is off without a restart', async () => {
    const start = on('systemctl show -p ActiveEnterTimestampMonotonic --value nova-core');
    // Core reads what its own programs need from /proc, which the unit may hide.
    const running = on("pgrep -fc '^(/[^ ]*/)?nova (broker|data|names|builder|preview)' || true").trim();
    const known = (await modules()).filter((m) => m.memory).length;
    console.log(`programs of single modules: ${running}, with a known size: ${known}`);
    if (Number(running) > 0) expect(known).toBeGreaterThan(0);
    await wish(page, 'settings.modules.set', { states: { CTR: 'view', LOG: 'off' } });
    await expect(wish(page, 'logs.sources', {})).rejects.toThrow(/MODULE-OFF/);
    expect((await modules()).find((m) => m.code === 'CTR')?.state).toBe('view');
    await page.goto(`${url}/#/logs`);
    await page.getByRole('dialog').getByRole('button', { name: 'Switch it on' }).click();
    await expect.poll(async () => (await modules()).find((m) => m.code === 'LOG')?.state).toBe('on');
    await wish(page, 'settings.modules.set', { states: { CTR: 'on' } });
    expect(on('systemctl show -p ActiveEnterTimestampMonotonic --value nova-core')).toBe(start);
  });

  await test.step('SET-07 the zone of the server is the one of the system', async () => {
    const zone = on('timedatectl show -p Timezone --value').trim();
    expect((await wish<{ serverZone: string }>(page, 'settings.region.get', {})).serverZone.replace('Etc/UTC', 'UTC')).toBe(zone.replace('Etc/UTC', 'UTC'));
    for (const z of ['Asia/Kolkata', 'Europe/Kyiv', 'America/Argentina/Buenos_Aires']) await wish(page, 'settings.personal.set', { key: 'set.time-zone', value: z });
    await wish(page, 'settings.personal.set', { key: 'set.time-zone', value: null });
  });

  await test.step('SET-05 and SET-10 back, and back again, also after a restart', async () => {
    const since = new Date(Date.now() - 1000).toISOString();
    await wish(page, 'settings.server.adjust', { key: 'mon.measuring-interval', value: 10 });
    const want = { area: 'server', to: 'before', scope: 'since', since };
    const plan = await wish<Plan>(page, 'settings.back.look', want);
    expect(plan.items.map((i) => i.key)).toContain('mon.measuring-interval');
    const { copy } = await wish<{ copy: string }>(page, 'settings.back.server', { ...want, mark: plan.mark });
    on('sudo systemctl restart nova-core');
    await expect.poll(() => wish(page, 'me.get', {}).then(() => true, () => false), { timeout: 60_000 }).toBe(true);
    const again = { area: 'server', to: 'copy', scope: 'all', copy };
    const back = await wish<Plan>(page, 'settings.back.look', again);
    expect(back.items.map((i) => i.key)).toContain('mon.measuring-interval');
    await wish(page, 'settings.server.adjust', { key: 'mon.measuring-interval', value: null });
  });

  await test.step('DSK-09 what a window follows goes on after Core was away', async () => {
    const unit = '/run/systemd/system/nvt-live.service';
    on(`printf '[Service]\\nExecStart=/bin/sleep 600\\n' | sudo tee ${unit} >/dev/null; sudo systemctl daemon-reload`);
    try {
      await page.goto(`${url}/#/services`);
      const row = page.getByRole('row', { name: /nvt-live/ });
      await expect(row).toContainText(/Off|Stopped/);
      on('sudo systemctl restart nova-core');
      await expect.poll(() => wish(page, 'me.get', {}).then(() => true, () => false), { timeout: 60_000 }).toBe(true);
      await page.waitForTimeout(4000);
      on('sudo systemctl start nvt-live');
      await expect(row).toContainText('Running');
    } finally {
      on(`sudo systemctl stop nvt-live; sudo rm -f ${unit}; sudo systemctl daemon-reload`);
    }
  });

  await test.step('DSK-10 a picture passes the web server and its rules for contents', async () => {
    await page.goto(`${url}/#/settings?group=look`);
    const png = Buffer.from(await page.evaluate(() => { const c = document.createElement('canvas'); c.width = 1600; c.height = 900; return c.toDataURL('image/png').split(',')[1]!; }), 'base64');
    await page.locator('input[type=file]').setInputFiles({ name: 'x.png', mimeType: 'image/png', buffer: png });
    await expect.poll(() => page.locator('img[src*="desktop.picture"]').evaluateAll((l) => (l as HTMLImageElement[])[0]?.naturalWidth)).toBe(1600);
    await page.getByRole('button', { name: 'Remove the picture' }).click();
    const manifest = await page.request.get(`${url}/nova.json`);
    expect([manifest.status(), manifest.headers()['content-type']]).toEqual([200, expect.stringContaining('json')]);
  });

  await test.step('DSK-05 and 06 a workspace, and a second device', async () => {
    await page.getByRole('button', { name: /^Workspaces/ }).click();
    await page.getByRole('button', { name: 'New workspace' }).click();
    await page.getByRole('textbox', { name: 'Name', exact: true }).fill('Trial');
    await page.keyboard.press('Enter');
    await expect(page.getByRole('button', { name: 'Workspaces, now Trial' })).toBeVisible();
    await page.waitForTimeout(1500);
    const second = await page.context().newPage();
    await second.goto(url!);
    await second.getByRole('dialog', { name: 'Continue on this device?' }).getByRole('button', { name: 'Continue here' }).click();
    await expect(second.getByRole('button', { name: 'Workspaces, now Trial' })).toBeVisible();
    await expect(page.getByText(/Your desktop continues on/)).toBeVisible();
    await second.close();
  });
});
