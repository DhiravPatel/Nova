import { userInfo } from 'node:os';
import { expect, test, type Page } from '@playwright/test';
import { device, Nova } from './server.ts';

const password = 'river candle orbit 77 maple';

/** The first way to sign in, and the check of the recovery codes. */
async function enroll(page: Page) {
  await page.getByLabel(/^Password for emergencies/).fill(password);
  await page.getByLabel('Password again').fill(password);
  await page.getByRole('button', { name: 'Create passkey and finish' }).click();
  const items = page.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem');
  await expect(items).toHaveCount(10);
  await page.getByLabel('Type one of the new codes').fill((await items.first().textContent())!);
  await page.getByRole('button', { name: 'Finish' }).click();
}
/** Critical: the typed name, and the identity if the last proof is too old. */
async function confirm(page: Page, name: string, verb: string, gone: () => Promise<unknown>) {
  const d = page.getByRole('alertdialog');
  await d.getByLabel(`Type ${name} to confirm`).fill(name);
  await d.getByRole('button', { name: verb }).click();
  const key = page.getByRole('button', { name: 'Use passkey' });
  const over = gone();
  await Promise.race([over, key.waitFor().then(() => key.click(), () => undefined)]);
  await over;
}
const choose = async (page: Page, label: string, option: RegExp | string) => {
  await page.getByRole('combobox', { name: label }).click();
  await page.getByRole('option', { name: option }).click();
};

test.describe('People with a real server', () => {
  const server = new Nova();
  test.beforeAll(() => server.start());
  test.afterAll(() => server.stop());

  test('invite, accept, ask, approve, explain, suspend, return, remove', async ({ browser }) => {
    const ours = await browser.newContext();
    const robin = await ours.newPage();
    await device(ours, robin);
    await robin.goto(`${server.url}/#claim=${server.code('claim-code')}`);
    await robin.getByRole('button', { name: 'Check code' }).click();
    await robin.getByLabel('Your name').fill('Robin Example');
    await robin.getByLabel('User name').fill('robin');
    await robin.getByRole('combobox').click();
    await robin.getByRole('option', { name: userInfo().username }).click();
    await enroll(robin);
    await expect(robin.getByRole('button', { name: /Robin Example/ })).toBeVisible();
    const open = async (address: string) => {
      await robin.goto('about:blank');
      await robin.goto(`${server.url}/#/${address}`);
    };

    // PRM-01: nothing exists before the link is used.
    await open('people?tab=people');
    await expect(robin.getByText('You are the only person here.')).toBeVisible();
    await robin.getByRole('button', { name: 'Invite person' }).first().click();
    await robin.getByLabel('Name', { exact: true }).fill('Sam Example');
    await choose(robin, 'Role', /^Viewer/);
    await choose(robin, 'Covers', /^Whole server/);
    await robin.getByRole('radio', { name: /^None/ }).click();
    await expect(robin.getByRole('region', { name: 'What changes' })).toContainText('Gains');
    await robin.getByRole('button', { name: 'Create invitation' }).click();
    const field = robin.getByRole('region', { name: 'Invitation link' });
    await confirm(robin, 'Sam Example', 'Create invitation', () => field.waitFor());
    const link = (await field.textContent())!;
    await robin.screenshot({ path: 'test-results/people-link.png' });

    const theirs = await browser.newContext();
    const sam = await theirs.newPage();
    await device(theirs, sam);
    await sam.goto(link);
    await expect(sam.getByText(/Robin Example/).first()).toBeVisible();
    expect(sam.url()).not.toContain('invite');
    await sam.screenshot({ path: 'test-results/people-offer.png' });
    await sam.getByRole('button', { name: 'Accept invitation' }).click();
    await enroll(sam);
    await expect(sam.getByRole('button', { name: /Sam Example/ })).toBeVisible();
    // The link works once.
    const again = await (await browser.newContext()).newPage();
    await again.goto(link);
    await expect(again.getByText('This invitation has expired. Ask for a new one.').first()).toBeVisible();

    // PRM-05 and PRM-10: Sam sees only what is their own, and why something is refused.
    await sam.goto(`${server.url}/#/people`);
    await expect(sam.getByRole('tab', { name: 'My access' })).toBeVisible();
    await expect(sam.getByRole('tab', { name: 'People', exact: true })).toHaveCount(0);
    await sam.getByRole('button', { name: 'Check access' }).click();
    await sam.getByRole('combobox', { name: 'Action' }).fill('files.write');
    await sam.getByRole('button', { name: 'Check', exact: true }).click();
    await expect(sam.getByText('Sam Example has no role and no single right that includes this.')).toBeVisible();
    // PRM-07
    await sam.getByRole('button', { name: 'Ask for this right' }).click();
    await sam.getByLabel('Reason').fill('I repair the page about prices.');
    await sam.getByRole('button', { name: 'Send request' }).click();
    await expect(sam.getByText('Your request was sent.')).toBeVisible();
    await open('people?tab=requests');
    await robin.getByRole('button', { name: 'Approve' }).click();
    const d = robin.getByRole('dialog');
    await expect(d.getByText('It covers the whole server.')).toBeVisible();
    await choose(robin, 'For how long', '4 hours');
    await robin.screenshot({ path: 'test-results/people-approve.png' });
    await d.getByRole('button', { name: 'Approve' }).click();
    await expect(robin.getByText('Sam Example has the right now.')).toBeVisible();
    await sam.goto('about:blank');
    await sam.goto(`${server.url}/#/people`);
    await expect(sam.getByText('Single right files.write').first()).toBeVisible();

    // PRM-09: the open desktop ends at once, and comes back with a new sign-in.
    await open('people?tab=people');
    await robin.getByRole('row', { name: /Sam Example/ }).dblclick();
    await robin.getByRole('button', { name: 'Suspend', exact: true }).click();
    await robin.getByRole('button', { name: 'Suspend Sam Example' }).click();
    await confirm(robin, 'Sam Example', 'Suspend', () => robin.getByText('1 session has ended.').waitFor());
    await expect(sam.getByRole('heading', { name: 'Your session has ended' })).toBeVisible({ timeout: 5000 });
    await robin.getByRole('button', { name: 'Finish' }).click();
    await robin.getByRole('button', { name: 'Let return' }).click();
    await confirm(robin, 'Sam Example', 'Let return', () => robin.getByText('Sam Example can sign in again.').waitFor());
    await robin.getByRole('button', { name: 'Remove', exact: true }).click();
    await robin.getByRole('button', { name: 'Remove Sam Example' }).click();
    await confirm(robin, 'Sam Example', 'Remove', () => robin.getByRole('button', { name: 'Finish' }).waitFor());
    await robin.getByRole('button', { name: 'Finish' }).click();
    await expect(robin.getByText('You are the only person here.')).toBeVisible();
  });
});
