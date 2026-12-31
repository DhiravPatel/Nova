import { execFileSync } from 'node:child_process';
import { expect, type Browser, type Page } from '@playwright/test';
import { device } from './server.ts';

/** What the tests on an installed server share. NOVA_URL and NOVA_SSH name it; it has to be one that can be thrown away. */
export const url = process.env['NOVA_URL'];
export const ssh = (process.env['NOVA_SSH'] ?? '').split(' ').filter(Boolean);
export const on = (cmd: string, input = '') => execFileSync(ssh[0]!, [...ssh.slice(1), cmd], { encoding: 'utf8', timeout: 60_000, input });

interface Answer { data?: never; error?: { code: string; message: string; detail?: string } }

/** Sends a wish as the page does; for critical ones the device says yes first. */
export async function wish<T>(page: Page, action: string, input: unknown, confirm?: string): Promise<T> {
  const r = await page.evaluate(async ([action, input, confirm]) => {
    const send = async (a: string, i: unknown, c?: string) => (await (await fetch(`/api/v1/wish/${a}`, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Nova': '1' }, body: JSON.stringify({ input: i, confirm: c === undefined ? undefined : { object: c } }),
    })).json()) as { data?: unknown; error?: { code: string; message: string } };
    let a = await send(action as string, input, confirm as string | undefined);
    if (a.error?.code === 'IDENTITY') {
      const o = (await send('iam.confirm.options', { action })).data as { passkey: { publicKey?: unknown } };
      const key = (o.passkey.publicKey ?? o.passkey) as PublicKeyCredentialRequestOptionsJSON;
      const c = (await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(key) })) as PublicKeyCredential;
      const said = await send('iam.confirm', { action, passkey: c.toJSON() });
      a = said.error ? said : await send(action as string, input, confirm as string | undefined);
    }
    return a;
  }, [action, input, confirm] as const) as Answer;
  if (r.error) throw new Error(`${action}: ${r.error.code} ${r.error.message} ${r.error.detail ?? ''}`);
  return r.data as T;
}

interface Job { id: string; state: string; error?: { code: string; message: string }; result?: never }

export async function job<T>(page: Page, action: string, input: unknown, confirm?: string): Promise<T> {
  const start = await wish<Job>(page, action, input, confirm);
  for (const end = Date.now() + 480_000; Date.now() < end; await page.waitForTimeout(150)) {
    const j = await wish<Job>(page, 'jobs.get', { id: start.id });
    if (j.state === 'succeeded') return j.result as T;
    if (['failed', 'stopped', 'interrupted'].includes(j.state)) throw new Error(`${action}: ${j.error?.code} ${j.error?.message}`);
  }
  throw new Error(`${action} did not end`);
}

/** Claims the server as its first owner. */
export async function claimed(browser: Browser): Promise<Page> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await device(context, page);
  const code = /#claim=([\w-]+)|^\s*((?:[A-Z0-9]{4,5}-)+[A-Z0-9]{4,5})\s*$/m.exec(on('sudo nova claim-code'))!;
  await page.goto(`${url}/#claim=${code[1] ?? code[2]}`);
  await page.getByRole('button', { name: 'Check code' }).click();
  await page.getByLabel('Your name').fill('Robin Example');
  await page.getByLabel('User name').fill('robin');
  await page.getByRole('combobox').click();
  await page.getByRole('option', { name: /^robin/ }).click();
  await page.getByLabel(/^Password for emergencies/).fill('river candle orbit 77 maple');
  await page.getByLabel('Password again').fill('river candle orbit 77 maple');
  await page.getByRole('button', { name: 'Create passkey and finish' }).click();
  const first = await page.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem').first().textContent();
  await page.getByLabel('Type one of the new codes').fill(first!);
  await page.getByRole('button', { name: 'Finish' }).click();
  await expect(page.getByRole('button', { name: /Robin Example/ })).toBeVisible();
  return page;
}
