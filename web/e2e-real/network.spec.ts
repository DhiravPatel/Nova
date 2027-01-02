import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * NET-01 to 03 on an installed package. It expects a server nobody has claimed and the account "robin". It changes nothing in
 * the network. NOVA_ENGINE=docker also tests from a container; the engine has to be there, with an image "nova-net-trial" that stays alive.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.describe.configure({ mode: 'serial', timeout: 300_000 });

interface View { works: boolean; step: string; why: string; links: { step: string; state: string }[]; addresses: { address: string }[] }
interface Tested { server: View; container?: View; left: number }
interface Talks { total: number; groups: { title: string; rows: { door: number; program: string; direction: string }[] }[] }

let page: Page;
test.beforeAll(async ({ browser }) => {
  page = await claimed(browser);
  on('sudo systemctl reset-failed trial-net 2>/dev/null; sudo systemd-run -q --unit trial-net -p DynamicUser=yes python3 -m http.server 7201 --bind 127.0.0.1 --directory /usr/share/doc');
});
test.afterAll(() => { if (url && ssh.length) on('sudo systemctl stop trial-net; true'); });

test('NET-01: the addresses are those of the system, and the way out is known', async () => {
  const real = on("ip -o addr show scope global | awk '{print $4}' | cut -d/ -f1").trim().split('\n');
  const o = await wish<{ addresses: { address: string; inner?: string }[]; cards: { name: string }[]; servers: string[] }>(page, 'network.get', {});
  const main = on("ip -4 route get 192.0.2.1 | sed -n 's/.* src \\([^ ]*\\).*/\\1/p'").trim();
  expect(real).toContain(main);
  expect(o.addresses.map((a) => a.address)).toContain(main);
  expect(o.servers.length).toBeGreaterThan(0);
  const since = Date.now();
  const p = await wish<{ v4: { state: string }; v6: { state: string } }>(page, 'network.path', {});
  console.log(`way out: v4 ${p.v4.state}, v6 ${p.v6.state}, after ${Date.now() - since} ms`);
  expect([p.v4.state, p.v6.state]).toContain('works');
});

test('NET-02: says where a connection fails, and refuses what it must not touch', async () => {
  const good = await wish<Tested>(page, 'network.test', { target: 'http://127.0.0.1:7201', from: 'server' });
  expect(good.server, JSON.stringify(good.server)).toMatchObject({ works: true });
  const shut = await wish<Tested>(page, 'network.test', { target: '127.0.0.1', port: 7202, from: 'server' });
  expect(shut.server).toMatchObject({ works: false, step: 'door', why: 'refused' });
  const none = await wish<Tested>(page, 'network.test', { target: 'no-such-name.invalid', port: 443, from: 'server' });
  expect(none.server).toMatchObject({ works: false, step: 'name' });
  for (const target of ['169.254.169.254:80', '[::ffff:169.254.169.254]:80', '224.0.0.1:80', '0.0.0.0:80', '127.0.0.1:8443', '-x:80', 'a b:80']) {
    await expect(wish(page, 'network.test', { target, from: 'server' }), target).rejects.toThrow(/NET-|INVALID/);
  }
});

test('NET-02-T03: from a container', async () => {
  const engine = process.env['NOVA_ENGINE'];
  test.skip(!engine, 'NOVA_ENGINE names an engine');
  on(`sudo ${engine} run -d --name trial-net nova-net-trial`);
  try {
    await wish(page, 'containers.connect', { engine, use: 'full' }, engine === 'docker' ? 'Docker' : 'Podman');
    const found = async () => (await wish<{ containers: { id: string; name: string }[] }>(page, 'network.places', {})).containers.find((c) => c.name === 'trial-net')?.id;
    await expect.poll(found, { timeout: 30_000 }).toBeTruthy();
    const id = await found();
    const before = on(`sudo ${engine} ps -aq | wc -l`);
    const t = await wish<Tested>(page, 'network.test', { target: '127.0.0.1', port: 7201, from: 'container', container: id });
    expect(t.server.works).toBe(true);
    expect(t.container).toMatchObject({ works: false, step: 'door' }); // its own 127.0.0.1
    expect(on(`sudo ${engine} ps -aq | wc -l`)).toBe(before);
  } finally {
    on(`sudo ${engine} rm -f trial-net`);
  }
});

test('NET-03: an open connection appears with its program', async () => {
  on("nohup python3 -c \"import socket,time; s=socket.create_connection(('127.0.0.1',7201)); time.sleep(40)\" >/dev/null 2>&1 &");
  await expect.poll(async () => JSON.stringify((await wish<Talks>(page, 'network.talks', { group: 'door', inner: true, search: '7201' })).groups), { timeout: 20_000 }).toContain('7201');
  await page.goto(`${url}/#/network?tab=talks`);
  await expect(page.getByRole('tab', { name: 'Open connections' })).toBeVisible();
  await expect(page.getByText(/^\d+ connections?\./)).toBeVisible();
});
