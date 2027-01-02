import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * The App store on an installed package, with a real engine and images from their registries.
 * It expects a server nobody has claimed, the account "robin", Docker and about 2 GB of space.
 */
interface App { id: string; name: string; version: string; state: string; port: number; secret?: string; project: string; parts: { service: string; state: string }[] }
interface Look { volumes: { name: string; size: number }[]; exported: boolean; neighbours: unknown[] }
const docker = (cmd: string) => on(`sudo docker ${cmd}`).trim();

test('the store: installs with a data base, keeps the data through removal, and leaves nothing behind', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(900_000);
  // What an earlier run of this trial left when it stopped halfway.
  on('for k in "container:rm -f" "volume:rm" "network:rm"; do w=${k%%:*}; sudo docker $w ls -q $([ $w = container ] && echo -a) --filter label=com.docker.compose.project=feeds | xargs -r sudo docker $w ${k#*:}; done');
  const before = { volumes: docker('volume ls -q'), networks: docker('network ls -q --no-trunc') };
  const page = await claimed(browser);
  page.setDefaultTimeout(30_000);
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));
  await wish(page, 'containers.connect', { engine: 'docker', use: 'full' }, 'Docker');
  /** The question for the passkey comes only if the last one is too old, and a moment after the yes. */
  const identity = async () => {
    const key = page.getByRole('button', { name: 'Use passkey' });
    if (await key.waitFor({ timeout: 5_000 }).then(() => true, () => false)) await key.click();
  };
  const list = () => wish<{ apps: App[]; kept: App[] }>(page, 'store.installed', {});

  await test.step('the page finds and installs', async () => {
    await page.goto(`${url}/#/store`);
    await page.getByRole('textbox', { name: 'Search by what you need' }).fill('something for feeds');
    await page.getByRole('button', { name: 'Miniflux' }).click();
    await page.getByRole('button', { name: 'Install Miniflux' }).click();
    const d = page.getByRole('dialog');
    await d.getByRole('textbox', { name: /^Name/ }).fill('feeds');
    await d.getByRole('button', { name: 'Install Miniflux' }).click();
    const ask = page.getByRole('alertdialog');
    await ask.getByRole('textbox').fill('feeds');
    await ask.getByRole('button', { name: 'Install Miniflux' }).click();
    await identity();
    await expect(page.getByText('It is installed and has answered.')).toBeVisible({ timeout: 400_000 });
  });

  const app = (await list()).apps.find((a) => a.name === 'feeds')!;
  await test.step('it answers, only on this server, and its password is in Secrets', async () => {
    expect(app.state).toBe('ready');
    expect(app.secret).toBeTruthy();
    expect(on(`curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:${app.port}/`)).toBe('200');
    expect(docker(`ps --filter label=com.docker.compose.project=feeds --format '{{.Ports}}'`)).not.toMatch(/0\.0\.0\.0|\[::\]/);
    const { value } = await wish<{ value: string }>(page, 'secrets.reveal', { secret: app.secret, name: 'FEEDS_FIRST_PASSWORD', reason: 'first sign-in' }, 'FEEDS_FIRST_PASSWORD');
    expect(on(`curl -s -o /dev/null -w '%{http_code}' -u admin:${value} http://127.0.0.1:${app.port}/v1/me`)).toBe('200');
    expect(on(`sudo sh -c 'grep -rl -- "${value}" /var/log/nova /var/lib/nova 2>/dev/null || true'`).trim()).toBe('');
    on(`curl -s -u admin:${value} -H 'Content-Type: application/json' -d '{"title":"kept words"}' http://127.0.0.1:${app.port}/v1/categories`);
  });

  await test.step('data that are kept come back', async () => {
    const gone = await job<{ stayed: { what: string }[] }>(page, 'store.remove', { app: app.id, name: 'feeds', data: 'keep' }, 'feeds');
    expect(gone.stayed.map((s) => s.what)).toContain('data');
    expect(docker('ps -aq --filter label=com.docker.compose.project=feeds')).toBe('');
    await job(page, 'store.kept.back', { app: app.id, name: 'feeds' });
    const a = (await list()).apps.find((x) => x.id === app.id)!;
    const { value } = await wish<{ value: string }>(page, 'secrets.reveal', { secret: a.secret, name: 'FEEDS_FIRST_PASSWORD', reason: 'first sign-in' }, 'FEEDS_FIRST_PASSWORD');
    await expect.poll(() => on(`curl -s -u admin:${value} http://127.0.0.1:${a.port}/v1/categories || true`), { timeout: 60_000 }).toContain('kept words');
  });

  await test.step('the data are saved, and then everything goes', async () => {
    await page.goto(`${url}/#/store?tab=installed&app=${app.id}&remove~=true`);
    await page.getByRole('radio', { name: /Save the data as a file/ }).click();
    const file = page.waitForEvent('download', { timeout: 120_000 });
    await page.getByRole('button', { name: 'Save the data as a file' }).click();
    const ask = page.getByRole('alertdialog');
    await ask.getByRole('textbox').fill('feeds');
    await ask.getByRole('button', { name: 'Save the data as a file' }).click();
    await identity();
    expect((await file).suggestedFilename()).toMatch(/^feeds-.*\.tar$/);
    await (await file).path();
    await expect.poll(async () => (await wish<Look>(page, 'store.remove.look', { app: app.id })).exported, { timeout: 60_000 }).toBe(true);
    await job(page, 'store.remove', { app: app.id, name: 'feeds', data: 'export' }, 'feeds');
    expect(docker('volume ls -q')).toBe(before.volumes);
    expect(docker('network ls -q --no-trunc')).toBe(before.networks);
    expect((await list()).apps).toEqual([]);
  });

  await test.step('the list cannot be exchanged for a foreign one', async () => {
    await expect(wish(page, 'store.list.import', { text: '{"kind":"nova-store-v1","payload":"e30=","signatures":[]}' })).rejects.toThrow('APP-LIST-SIGNATURE');
  });
  expect(bad).toEqual([]);
});
