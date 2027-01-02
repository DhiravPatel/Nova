import { spawn } from 'node:child_process';
import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * IAM-12, API-01, API-02 and API-05 on an installed package: a token does only what it was made for and ends at once, the
 * companion is signed in through the browser, and no secret stays anywhere. It expects a server nobody has claimed.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(300_000);
test.describe.configure({ mode: 'serial' });

let page: Page;
test.beforeAll(async ({ browser }) => { page = await claimed(browser); });
test.afterAll(() => { on('rm -rf ~/.config/nova'); });

interface Made { token: { id: string; name: string }; secret: string }
const make = (name: string, permission: string) => wish<Made>(page, 'iam.tokens.create', { name, days: 1, networks: [], rights: [{ permission, scope: { kind: 'everything' } }] }, name);
/** The token goes through the input of curl, so that it is in no list of processes. */
const ask = (secret: string, action: string, input = '{}') => JSON.parse(on(`curl -s --max-time 10 -K - -H 'Content-Type: application/json' -d '{"input":${input}}' http://127.0.0.1:8443/api/v1/wish/${action}`, `header = "Authorization: Bearer ${secret}"\n`)) as { data?: unknown; error?: { code: string } };

test('IAM-12: a token does one thing, ends at once, and its secret is nowhere', async () => {
  const made = await make('nv-one', 'services.read');
  expect(ask(made.secret, 'services.list').error).toBeUndefined();
  for (const other of ['iam.tokens.list', 'prm.people.list', 'audit.list']) expect(ask(made.secret, other).error?.code).toMatch(/^(NO-PERMISSION|NOT-FOUND|FORBIDDEN)$/);
  // Not for programs at all: signing in a companion, and an identity check.
  expect(ask(made.secret, 'iam.companion.look', '{"code":"BCDF-GHJK"}').error).toBeDefined();
  // The last part only, as somebody would search for it.
  const part = made.secret.slice(-43);
  expect(on('sudo grep -rlaF -f - /var/lib/nova /var/log /run/nova* 2>/dev/null || true', `${part}\n`).trim()).toBe('');
  expect(on('umask 077; p=$(mktemp); cat > $p; sudo journalctl --since -15min --no-pager -o cat | grep -cF -f $p; rm -f $p', `${part}\n`).trim()).toBe('0');
  await wish(page, 'iam.tokens.revoke', { id: made.token.id, name: made.token.name }, made.token.name);
  expect(ask(made.secret, 'services.list').error?.code).toBe('TOKEN');
});

test('IAM-12: a restart of NOVA keeps a token, and a revoked one stays revoked', async () => {
  const [a, b] = [await make('nv-stays', 'services.read'), await make('nv-goes', 'services.read')];
  await wish(page, 'iam.tokens.revoke', { id: b.token.id, name: b.token.name }, b.token.name);
  on('sudo systemctl restart nova-core');
  await expect.poll(() => { try { return ask(a.secret, 'services.list').error?.code ?? 'fine'; } catch { return 'away'; } }, { timeout: 60_000 }).toBe('fine');
  expect(ask(b.secret, 'services.list').error?.code).toBe('TOKEN');
});

test('API-01: the reference tries a function with a token', async () => {
  const made = await make('nv-try', 'services.read');
  await page.goto('about:blank');
  await page.goto(`${url}/#/interface?function=services.list`);
  await page.getByRole('radio', { name: 'An access token' }).click();
  await page.getByRole('textbox', { name: /^Access token/ }).fill(made.secret);
  // Without a group the list holds only the services of this server's people; NOVA itself belongs to the system.
  await page.getByRole('textbox', { name: /^group/ }).fill('all');
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Answer' })).toContainText('nova-core.service');
  await expect(page.getByText(/^This needs the right to/)).toBeVisible();
  await expect(page.getByRole('region', { name: 'As a program' })).not.toContainText(made.secret);
  expect(page.url()).not.toContain(made.secret);
});

test('API-02: the companion signs in through the browser and stops when it is revoked', async () => {
  const run = spawn(ssh[0]!, ['-tt', ...ssh.slice(1), 'BROWSER=true nova sign-in --name nv-here'], { stdio: ['pipe', 'pipe', 'pipe'] });
  let said = '';
  run.stdout.on('data', (b: Buffer) => { said += b.toString(); });
  const over = new Promise<number | null>((done) => run.on('close', done));
  await expect.poll(() => said, { timeout: 20_000 }).toMatch(/type the code [A-Z0-9]{4}-[A-Z0-9]{4}/);
  const code = /type the code ([A-Z0-9]{4}-[A-Z0-9]{4})/.exec(said)![1]!;
  await page.goto('about:blank');
  await page.goto(`${url}/#/account?tab=tokens&open=companion`);
  const dialog = page.getByRole('dialog', { name: 'Sign in the command-line companion' });
  await dialog.getByLabel(/^Code/).fill(code);
  await dialog.getByRole('button', { name: 'Look who is waiting' }).click();
  await dialog.getByRole('radio', { name: /Only look/ }).click();
  await dialog.getByRole('button', { name: 'Allow' }).click();
  await page.getByRole('button', { name: 'Use passkey' }).click();
  expect(await over).toBe(0);
  expect(said).toContain('Signed in to');
  expect(said).not.toMatch(/nova_[a-z0-9]{24}_/);
  expect(on('stat -c %a ~/.config/nova; find ~/.config/nova -type f -perm /077').trim()).toBe('700');
  // API-02-T03: a script gets JSON and is never asked.
  expect(JSON.stringify(JSON.parse(on(`nova list services --input '{"group":"all"}' --output programs`)))).toContain('nova-core.service');
  expect(on('nova restart services --input \'{"unit":"cron.service"}\' --output programs </dev/null >/dev/null 2>&1; echo $?').trim()).toMatch(/^[34]$/);
  const list = await wish<{ id: string; name: string }[]>(page, 'iam.tokens.list', {});
  const mine = list.find((x) => x.name.startsWith('Companion on'))!;
  await wish(page, 'iam.tokens.revoke', { id: mine.id, name: mine.name }, mine.name);
  expect(on('nova list services --output programs </dev/null >/dev/null 2>&1; echo $?').trim()).not.toBe('0');
});
