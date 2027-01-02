import { execFileSync } from 'node:child_process';
import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * UPD-05, UPD-06, UPD-10 and INS-15 on an installed package. It changes files of NOVA and restarts it, so the server
 * has to be one that can be thrown away, and nobody may have claimed it. NOVA_DEB is the package on the server it was
 * installed from. NOVA_SOURCE is the folder test/linux/source.sh made from the same package: the server then gets its
 * own package source, and the update itself is tried as well.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(600_000);

const unit = '/usr/lib/systemd/system/nova-preview.service';
const deb = process.env['NOVA_DEB'] ?? '/tmp/nvt-0.1.0.deb';
const source = process.env['NOVA_SOURCE'];
const served = '/tmp/nvt-source';

test.beforeAll(() => {
  if (!source) return;
  const tar = execFileSync('tar', ['--no-xattrs', '-C', source, '-cf', '-', '.'], { maxBuffer: 1 << 30, stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, COPYFILE_DISABLE: '1' } });
  execFileSync(ssh[0]!, [...ssh.slice(1), `rm -rf ${served} && mkdir ${served} && tar -C ${served} -xf -`], { input: tar, timeout: 120_000 });
  on(`sudo systemd-run --quiet --collect --unit=nvt-source --working-directory=${served} python3 -m http.server 8099 --bind 127.0.0.1`);
});
test.afterAll(() => {
  if (source) on(`sudo systemctl stop nvt-source nvt-stays; rm -rf ${served}`);
  on('sudo nova safe-mode --end --yes || true');
  on(`sudo nova repair --files --yes --put-back ${unit} --from ${deb} || true`);
});

test('health, facts, repair and safe mode', async ({ browser }) => {
  const page = await claimed(browser);
  const health = async () => {
    await page.goto('about:blank');
    await page.goto(`${url}/#/updates?tab=health`);
  };

  await test.step('UPD-05: every part answers', async () => {
    await health();
    await expect(page.getByText('All parts of NOVA answer.')).toBeVisible();
  });

  await test.step('UPD-10: the facts name neither the account nor the server', async () => {
    await page.getByRole('button', { name: 'Collect facts' }).click();
    await expect(page.getByText('Read everything before you store it')).toBeVisible();
    const text = (await page.locator('pre[tabindex="0"]').allTextContents()).join('\n');
    expect(text).not.toContain('robin');
    expect(text).not.toContain(on('hostname').trim());
    await page.getByRole('button', { name: 'Discard' }).click();
  });

  await test.step('INS-15: nothing wrong means nothing changed', () => {
    const started = () => on('systemctl show -p ActiveEnterTimestampMonotonic nova-core nova-web');
    const before = started();
    on('sudo nova repair --files --yes');
    expect(started()).toBe(before);
  });

  await test.step('INS-15: a damaged unit is named and put back', async () => {
    const sum = () => on(`sha256sum ${unit}`);
    const before = sum();
    on(`echo '# nv-upd' | sudo tee -a ${unit} >/dev/null`);
    await page.getByRole('button', { name: 'Compare now' }).click();
    await expect(page.getByRole('rowheader', { name: unit })).toBeVisible();
    on(`sudo nova repair --files --yes --put-back ${unit} --from ${deb}`);
    expect(sum()).toBe(before);
  });

  await test.step('INS-15: without a file the package comes from the source', () => {
    if (!source) return;
    const before = on(`sha256sum ${unit}`);
    on(`echo '# nv-upd' | sudo tee -a ${unit} >/dev/null`);
    on(`sudo nova repair --files --yes --put-back ${unit}`);
    expect(on(`sha256sum ${unit}`)).toBe(before);
  });

  await test.step('UPD-06: safe mode starts, shows itself and ends', async () => {
    on('sudo nova safe-mode --yes --reason trial');
    await health();
    await expect(page.getByText(/^NOVA runs in safe mode since/)).toBeVisible();
    on('sudo nova safe-mode --end');
    await health();
    await expect(page.getByText(/^NOVA runs in safe mode since/)).toBeHidden();
    await expect(page.getByText(/^NOVA was in safe mode from/)).toBeVisible();
  });

  await test.step('UPD-01, UPD-02: the offered version is installed from the page and kept', async () => {
    if (!source) return;
    await page.goto('about:blank');
    await page.goto(`${url}/#/updates`);
    await page.getByRole('button', { name: 'Check for new version' }).click();
    await expect(page.getByText('NOVA 0.2.0', { exact: true })).toBeVisible({ timeout: 60_000 });
    await expect(page.getByText('A trial.')).toBeVisible();
    await wish(page, 'settings.server.set', { key: 'upd.watch-after-an-update', value: 2 }, 'Watch after an update');
    on('sudo systemd-run --quiet --collect --unit=nvt-stays sleep 900');
    const other = on('systemctl show -p MainPID --value nvt-stays');
    await page.getByRole('button', { name: 'Update to 0.2.0' }).click();
    await page.getByRole('alertdialog').getByRole('textbox').fill('0.2.0');
    await page.getByRole('alertdialog').getByRole('button', { name: 'Update to 0.2.0' }).click();
    await page.getByRole('button', { name: 'Use passkey' }).click();
    const version = async () => ((await (await fetch(`${url}/api/v1/hello`)).json()) as { data?: { version?: string }; version?: string });
    await expect.poll(async () => JSON.stringify(await version().catch(() => '')), { timeout: 120_000 }).toContain('"0.2.0"');
    await expect(page.getByText('NOVA was updated to 0.2.0.')).toBeVisible({ timeout: 240_000 });
    await health();
    await expect(page.getByText('All parts of NOVA answer.')).toBeVisible();
    expect(on('dpkg-query -W -f \'${Version}\' nova-desktop')).toContain('0.2.0');
    expect(on('systemctl show -p MainPID --value nvt-stays')).toBe(other);
  });
});
