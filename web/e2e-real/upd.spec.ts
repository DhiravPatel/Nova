import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url } from './real.ts';

/**
 * UPD-05, UPD-06, UPD-10 and INS-15 on an installed package. It changes files of NOVA and restarts it, so the server
 * has to be one that can be thrown away, and nobody may have claimed it.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(300_000);

const unit = '/usr/lib/systemd/system/nova-preview.service';
test.afterAll(() => {
  on('sudo nova safe-mode --end --yes || true');
  on(`sudo nova repair --files --yes --put-back ${unit} || true`);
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
    on(`sudo nova repair --files --yes --put-back ${unit}`);
    expect(sum()).toBe(before);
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
});
