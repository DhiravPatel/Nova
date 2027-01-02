import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * INS-06 and INS-10: whatever happens to NOVA's own address, the SSH tunnel leads in, and root has a way back on the
 * console that needs no address at all. A card without a cable stands for the private network. Nothing is asked of a
 * certificate authority. It expects a server nobody has claimed, and one that can be thrown away.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(300_000);
test.describe.configure({ mode: 'serial' });

const card = 'nv-addr';
const host = '10.213.8.1';
const answers = (at: string) => on(`curl -sk -o /dev/null -w '%{http_code}' --max-time 3 ${at} || true`).trim();
const inner = () => answers('http://127.0.0.1:8443/');
const own = () => answers(`https://${host}:8443/`);
const plan = { mode: 'private', name: '', port: 0, who: 'private', allow: [], proxies: [], card, source: 'own', keep: false, without: false };

let page: Page;
interface Reach { active: object | null; opening: { state: string } | null; left?: number }
const reach = () => wish<Reach>(page, 'ins.reach.get', {});
const open = async () => {
  await wish(page, 'ins.reach.begin', plan, card);
  await expect.poll(async () => (await reach()).opening?.state, { timeout: 30_000 }).toBe('ready');
  await wish(page, 'ins.reach.try', {});
  await expect.poll(own, { timeout: 15_000 }).toBe('200');
};

test.beforeAll(async ({ browser }) => {
  on(`sudo ip link add ${card} type dummy && sudo ip addr add ${host}/24 dev ${card} && sudo ip link set ${card} up`);
  page = await claimed(browser);
});
test.afterAll(() => { on(`sudo systemctl start nova-core; sudo ip link del ${card}; true`); });

test('the trial ends even if Core is away', async () => {
  await open();
  on('sudo systemctl stop nova-core.socket nova-core');
  // The Front Door keeps the time by itself.
  await expect.poll(own, { timeout: 140_000, intervals: [3000] }).not.toBe('200');
  on('sudo systemctl start nova-core.socket nova-core');
  await expect.poll(inner, { timeout: 60_000 }).toBe('200');
  await expect.poll(async () => { try { return (await reach()).active; } catch { return 'away'; } }, { timeout: 60_000 }).toBeNull();
  // Core closes the forgotten trial in its first seconds.
  await expect.poll(async () => (await reach()).opening, { timeout: 20_000 }).toBeNull();
  expect(own()).not.toBe('200');
});

test('the network disappears during the trial, and the tunnel stays', async () => {
  await open();
  on(`sudo ip link set ${card} down`);
  expect(inner()).toBe('200');
  expect((await reach()).active).toBeNull();
  await wish(page, 'ins.reach.stop', {});
  on(`sudo ip link set ${card} up`);
  expect(own()).not.toBe('200');
});

test('a wrong Host or a foreign name never closes the inner address', async () => {
  expect(on(`curl -s -o /dev/null -w '%{http_code}' -H 'Host: evil.example' http://127.0.0.1:8443/`).trim()).not.toBe('000');
  await expect(wish(page, 'ins.reach.begin', { ...plan, card: 'lo' }, 'lo')).rejects.toThrow(/INS-10-E2|INVALID/);
  expect(inner()).toBe('200');
});

test('the console says how to get in, and root can make a new way to sign in', async ({ browser }) => {
  expect(on('nova doctor; true')).toMatch(/ssh -N -L 8443:localhost:8443/);
  const name = on('hostname').trim();
  const said = on(`sudo nova recover --server '${name}' --reason 'nv trial'`);
  const code = /#claim=([\w-]+)/.exec(said)?.[1];
  expect(code).toBeTruthy();
  const other = await (await browser.newContext()).newPage();
  await other.goto(`${url}/#claim=${code}`);
  await expect(other.getByLabel('Code from the server')).toHaveValue(code!);
});
