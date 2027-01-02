import { expect, test, type Page } from '@playwright/test';
import { device, Nova, someNova, totp, type AnyNova } from './server.ts';

const password = 'river candle orbit 77 maple';

async function person(page: Page, server: AnyNova, link: string) {
  await page.goto(`${server.url}/#claim=${link}`);
  await expect(page.getByLabel('Code from the server')).toHaveValue(link);
  expect(page.url()).not.toContain('claim=');
  await page.getByRole('button', { name: 'Check code' }).click();
  await page.getByLabel('Your name').fill('Robin Example');
  await page.getByLabel('User name').fill('robin');
  await page.getByRole('combobox').click();
  await page.getByRole('option', { name: new RegExp(`^${server.account}`) }).click();
}
async function codes(page: Page): Promise<string[]> {
  const items = page.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem');
  await expect(items).toHaveCount(10);
  return items.allTextContents();
}
/** Opens an application by its address, as a bookmark does. */
const open = async (page: Page, server: AnyNova, address: string) => {
  await page.goto('about:blank');
  await page.goto(`${server.url}/#/${address}`);
};
const signOut = async (page: Page) => {
  await page.getByRole('button', { name: /Robin Example/ }).click();
  await page.getByRole('menuitem', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: /^Sign in to/ })).toBeVisible();
};

test.describe('INS-05 and IAM-01 with a passkey', () => {
  const server = someNova();
  test.beforeAll(() => server.start());
  test.afterAll(() => server.stop());

  test('claims, signs in, confirms, recovers', async ({ browser }) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    const errors: string[] = [];
    page.on('console', (m) => m.type() === 'error' && errors.push(m.text()));
    page.on('pageerror', (e) => errors.push(String(e)));
    await device(context, page);

    // INS-05-T01
    await page.goto(server.url);
    await expect(page.getByRole('heading', { name: 'This server has no owner yet' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Sign in for development' })).toHaveCount(0);
    await page.getByLabel('Code from the server').fill('ABCDE-FGHJK-LMNPQ-RSTUV');
    await page.getByRole('button', { name: 'Check code' }).click();
    await expect(page.getByRole('alert').first()).toBeVisible();
    const code = server.code('claim-code');
    await page.goto('about:blank');
    await person(page, server, code);
    await page.getByLabel(/^Password for emergencies/).fill(password);
    await page.getByLabel('Password again').fill(password);
    await page.getByRole('button', { name: 'Create passkey and finish' }).click();
    const list = await codes(page);
    // IAM-04-T03
    await page.getByLabel('Type one of the new codes').fill('AAAA-AAAA-AAAA');
    await page.getByRole('button', { name: 'Finish' }).click();
    await expect(page.getByText('That is not one of the new codes. Check the list again.')).toBeVisible();
    await expect(page.getByText(list[0]!)).toBeVisible();
    await page.getByLabel('Type one of the new codes').fill(list[0]!.toLowerCase());
    await page.getByRole('button', { name: 'Finish' }).click();
    await expect(page.getByRole('button', { name: /Robin Example/ })).toBeVisible();

    // INS-05-T04: the link is dead for everybody else.
    const other = await (await browser.newContext()).newPage();
    await other.goto(`${server.url}/#claim=${code}`);
    await expect(other.getByRole('heading', { name: 'This server already has an owner.' })).toBeVisible();

    // IAM-01-T01, then IAM-01-T02 on a device without the passkey.
    await signOut(page);
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
    await expect(page.getByRole('button', { name: /Robin Example/ })).toBeVisible();
    // IAM-11 with a fresh check by passkey, then IAM-06-T01: the other browser is out within five seconds.
    const elsewhere = await (await browser.newContext()).newPage();
    await elsewhere.goto(server.url);
    await elsewhere.getByRole('button', { name: 'Use a password' }).click();
    await elsewhere.getByLabel('User name').fill('robin');
    await elsewhere.getByRole('textbox', { name: 'Password' }).fill(password);
    await elsewhere.getByRole('button', { name: 'Continue' }).click();
    await elsewhere.getByRole('button', { name: 'Use a recovery code' }).or(elsewhere.getByLabel('Recovery code')).first().waitFor();
    await elsewhere.getByLabel('Recovery code').fill(list[1]!);
    await elsewhere.getByRole('button', { name: 'Sign in' }).click();
    // The desktop is open in the other browser (DSK-06).
    await elsewhere.getByRole('dialog', { name: 'Continue on this device?' }).getByRole('button', { name: 'Keep both' }).click();
    await expect(elsewhere.getByRole('button', { name: /Robin Example/ })).toBeVisible();
    await open(page, server, 'account?tab=methods&open=password');
    await page.getByRole('textbox', { name: 'New password', exact: true }).fill(`${password} two`);
    await page.getByRole('textbox', { name: 'New password again' }).fill(`${password} two`);
    await page.getByRole('dialog').getByRole('button', { name: 'Change password' }).click();
    await expect(page.getByRole('heading', { name: 'Confirm that it is you' })).toBeVisible();
    await page.screenshot({ path: 'test-results/confirm.png' });
    await page.getByRole('button', { name: 'Use passkey' }).click();
    await expect(page.getByText('Your password was changed and 1 other session ended.')).toBeVisible();
    await expect(elsewhere.getByRole('heading', { name: 'Your session has ended' })).toBeVisible({ timeout: 5000 });
    await page.screenshot({ path: 'test-results/methods.png' });
    await open(page, server, 'account?tab=sessions');
    await expect(page.getByText('This browser')).toBeVisible();
    await page.screenshot({ path: 'test-results/sessions.png' });

    // INS-07 and INS-12
    await open(page, server, 'welcome?tab=connection');
    await expect(page.getByRole('region', { name: 'Command for the tunnel' })).toContainText(`ssh -N -L ${server.port}:127.0.0.1:${server.inner}`);
    await page.screenshot({ path: 'test-results/connection.png' });
    await open(page, server, 'welcome?tab=doctor');
    await page.getByLabel(/^Address you tried/).fill('https://203.0.113.9');
    await page.getByRole('button', { name: 'Check connection' }).click();
    await expect(page.getByText(`Start the SSH tunnel and open http://localhost:${server.inner}.`)).toBeVisible();
    await page.screenshot({ path: 'test-results/doctor.png' });
    // INS-14
    await open(page, server, 'welcome');
    await page.getByRole('radio', { name: /With a small sample/ }).click();
    await expect(page.getByText('0 of 5 steps')).toBeVisible();
    await page.screenshot({ path: 'test-results/start.png' });

    const stranger = await browser.newContext();
    const second = await stranger.newPage();
    await device(stranger, second);
    await second.goto(server.url);
    await second.getByRole('button', { name: 'Sign in with a passkey' }).click();
    await expect(second.getByText('The sign-in was not finished.')).toBeVisible();

    // The number leads to the name, because passkeys need one.
    await second.goto(server.url.replace('localhost', '127.0.0.1'));
    await expect(second.getByRole('button', { name: 'Sign in with a passkey' })).toHaveCount(0);
    await second.getByRole('button', { name: /^Open localhost/ }).click();
    await expect(second.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible();

    // IAM-10-T01: root resets, the open desktop ends within five seconds.
    const reset = server.code('recover', '--server', server.console('status').match(/^NOVA .* on (\S+)$/m)?.[1] ?? '');
    await expect(page.getByRole('heading', { name: 'Your session has ended' })).toBeVisible({ timeout: 5000 });
    await second.goto('about:blank');
    await second.goto(`${server.url}/#claim=${reset}`);
    await expect(second.getByRole('heading', { name: 'Set up your sign-in again' })).toBeVisible();
    await second.getByRole('button', { name: 'Check code' }).click();
    await second.getByRole('button', { name: 'Create passkey and finish' }).click();
    await expect(second.getByText(/only work together with a password/)).toBeVisible();
    await second.getByRole('button', { name: 'Do this later' }).click();
    await expect(second.getByRole('button', { name: /Robin Example/ })).toBeVisible();
    await expect(second.getByText('Your recovery codes were never checked, so they may not be saved.')).toBeVisible(); // IAM-04-E1
    await second.screenshot({ path: 'test-results/reminder.png' });
    expect(errors.filter((e) => !/40[139]|42[29]/.test(e))).toEqual([]);
  });
});

test.describe('IAM-02 without passkeys', () => {
  const server = someNova();
  test.beforeAll(() => server.start());
  test.afterAll(() => server.stop());

  test('claims with password and app, signs in with app and with a recovery code', async ({ browser }) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    const code = server.code('claim-code');
    // A browser without passkeys: IAM-01-T06.
    await page.addInitScript(() => Reflect.deleteProperty(globalThis, 'PublicKeyCredential'));
    await person(page, server, code);
    await page.getByLabel(/^Password/).first().fill('short');
    await page.getByRole('button', { name: 'Continue to the app' }).click();
    await expect(page.getByText('Use at least 12 characters.')).toBeVisible();
    await page.getByLabel(/^Password/).first().fill(password);
    await page.getByLabel('Password again').fill(password);
    await page.getByRole('button', { name: 'Continue to the app' }).click();
    const secret = (await page.getByRole('region', { name: 'Key for typing' }).textContent())!;
    await page.screenshot({ path: 'test-results/app.png' });
    // IAM-03-T02 with the hint about the clock.
    await page.getByLabel('First code').fill(totp(secret, Date.now() - 300_000));
    await page.getByRole('button', { name: 'Finish' }).click();
    await expect(page.getByText(/The clock of your phone is about 5 minutes slow/)).toBeVisible();
    const used = totp(secret);
    await page.getByLabel('First code').fill(used);
    await page.getByRole('button', { name: 'Finish' }).click();
    const list = await codes(page);
    await page.screenshot({ path: 'test-results/codes.png' });
    await page.getByLabel('Type one of the new codes').fill(list[3]!);
    await page.getByRole('button', { name: 'Finish' }).click();
    await signOut(page);

    // IAM-02-T02, and no word about which entry was wrong.
    await page.getByLabel('User name').fill('nobody');
    await page.getByRole('textbox', { name: 'Password' }).fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByText('That user name and password do not match. Try again or use a recovery code.')).toBeVisible();
    await page.getByLabel('User name').fill('Robin');
    await page.getByRole('button', { name: 'Continue' }).click();
    // The code of the set-up was used, so it does not work a second time.
    await page.getByLabel('Code from your authenticator app').fill(used);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByText('That code did not work. Codes change every 30 seconds.')).toBeVisible();
    await page.getByRole('button', { name: 'Use a recovery code' }).click();
    await page.getByLabel('Recovery code').fill(list[3]!);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByText('9 recovery codes are left.')).toBeVisible();
    // Fixation: the cookie is new for every session and scripts cannot read it.
    const before = (await context.cookies()).find((x) => x.name !== 'nova_device' && x.httpOnly)!;
    expect(await page.evaluate(() => document.cookie)).toBe('');
    await signOut(page);
    expect((await context.cookies()).some((x) => x.name === before.name)).toBe(false);
  });
});

test.describe('development build', () => {
  test.skip(!!process.env['NOVA_URL'], 'a package holds no development build');
  const server = new Nova('nova-dev');
  test.beforeAll(() => server.start());
  test.afterAll(() => server.stop());
  test('signs in without proof', async ({ page }) => {
    await page.goto(server.url);
    await page.getByRole('button', { name: 'Sign in for development' }).click();
    await expect(page.getByRole('button', { name: /Dev Owner/ })).toBeVisible();
  });
});
