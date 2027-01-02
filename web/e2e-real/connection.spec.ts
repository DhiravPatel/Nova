import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url } from './real.ts';

/**
 * INS-06 and INS-10 on an installed package. A card without a cable stands for the private network, so no browser outside
 * can reach it: the trial has to go back by itself. Nothing is asked of a certificate authority.
 * It expects a server nobody has claimed.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(300_000);

test.beforeAll(() => { on('sudo ip link add nv-priv type dummy && sudo ip addr add 10.213.7.1/24 dev nv-priv && sudo ip link set nv-priv up'); });
test.afterAll(() => { on('sudo ip link del nv-priv; true'); });

const answers = (host: string) => on(`curl -sk -o /dev/null -w '%{http_code}' --max-time 3 https://${host}:8443/ || true`).trim();

test('INS-06-T02, INS-10: an unconfirmed address closes by itself and the tunnel stays', async ({ browser }) => {
  const page = await claimed(browser);
  await page.goto(`${url}/#/welcome?tab=connection`);
  await page.getByRole('button', { name: 'Choose another way' }).click();
  await page.getByRole('radiogroup', { name: 'Connection' }).getByRole('radio', { name: 'Private network' }).click();
  await page.getByRole('combobox', { name: /^Private network/ }).click();
  await page.getByRole('option', { name: /nv-priv/ }).click();
  await page.getByRole('button', { name: 'Check these choices' }).click();
  await expect(page.getByText('The private network is connected.')).toBeVisible();
  await page.getByRole('button', { name: 'Open this address' }).click();
  await page.getByRole('alertdialog').getByRole('textbox').fill('nv-priv');
  await page.getByRole('alertdialog').getByRole('button', { name: 'Open this address' }).click();
  await page.getByRole('button', { name: 'Use passkey' }).click();
  await page.getByRole('button', { name: 'Open it for two minutes' }).click();
  await expect(page.getByRole('progressbar', { name: /left$/ })).toBeVisible();
  await expect.poll(() => answers('10.213.7.1'), { timeout: 15_000 }).toBe('200');
  // The same port on no other card: the listener is bound to this one (%nv-priv).
  expect(on('sudo ss -Hltn "sport = :8443"').trim().split('\n').map((l) => l.split(/\s+/)[3]).sort()).toEqual(['10.213.7.1%nv-priv:8443', '127.0.0.1:8443', '[::1]:8443'].sort());
  await expect(page.getByText(/^Nobody confirmed the new address within two minutes/)).toBeVisible({ timeout: 140_000 });
  expect(answers('10.213.7.1')).not.toBe('200');
  expect(on('systemctl is-enabled nova-private.service || true').trim()).toBe('disabled');
  await page.reload();
  await expect(page.getByText('Only through the SSH tunnel')).toBeVisible();
});
