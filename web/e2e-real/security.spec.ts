import { execFileSync } from 'node:child_process';
import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * Firewall, SSH server, keys and blocks on an installed package (SEC-02 to 06), with a visitor in a network name space.
 * It expects a server that can be thrown away, that nobody has claimed, and the account "robin".
 * NOVA_SSH is any account that signs in by SSH with a key and may use sudo.
 * The safety timer asks for a new SSH connection as a proof. That is arrive(): on() may share one that was open before.
 */
interface Change { id: string; left: number }
interface Wall { doors: { proto: string; port: number; listens: boolean; reach: { who: string } }[] }
interface Ssh { passwords: string; root: string; methods: string; own?: object }
interface Keys { keys: { fingerprint: string; owner: string }[] }

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(900_000);

const inside = '198.51.100.1', visitor = '198.51.100.77', port = 18997, door = `${port}/tcp`;
const visit = () => on(`sudo ip netns exec nv-sec curl -s -o /dev/null --max-time 3 -w '%{http_code}' http://${inside}:${port}/ || true`).trim();
const clean = () => on(`sudo systemctl stop nv-sec-web 2>/dev/null; sudo systemctl reset-failed nv-sec-web 2>/dev/null; sudo ip netns del nv-sec 2>/dev/null; sudo ip link del nvsec0 2>/dev/null; true`);
const arrive = () => execFileSync(ssh[0]!, [...ssh.slice(1, -1), '-S', 'none', ssh.at(-1)!, 'true'], { timeout: 30_000 });
const sshd = () => on("sudo sshd -T 2>/dev/null | grep -E '^(passwordauthentication|permitrootlogin) ' | sort").trim();

test('SEC: a door closes and returns, SSH is hardened and returns, keys and blocks', async ({ browser }) => {
  clean();
  on(`sudo ip netns add nv-sec && sudo ip link add nvsec0 type veth peer name nvsec1 netns nv-sec && sudo ip addr add ${inside}/24 dev nvsec0 && sudo ip link set nvsec0 up && sudo ip -n nv-sec addr add ${visitor}/24 dev nvsec1 && sudo ip -n nv-sec link set nvsec1 up && sudo ip -n nv-sec link set lo up`);
  on(`sudo systemd-run --unit nv-sec-web --uid robin --working-directory /usr/share python3 -m http.server ${port}`);
  const page = await claimed(browser);
  try {
    await expect.poll(visit, { timeout: 20_000 }).toBe('200');
    const wall = await wish<Wall>(page, 'security.firewall.get', {});
    expect(wall.doors.some((d) => d.port === 22 && d.listens)).toBe(true);
    const close = { proto: 'tcp', port, who: 'nobody', from: [], reason: 'Trial', minutes: 1 };

    // Nobody confirms, and every program of NOVA is killed: the timer of systemd gives the old state back,
    // in time even if systemd reads its definitions again meanwhile, as with every package that is installed.
    const since = Date.now();
    await wish<Change>(page, 'security.firewall.set', close, door);
    expect(visit()).toBe('000');
    on(`sudo systemctl stop nova-core; sudo pkill -KILL -x nova; true`);
    await expect.poll(() => { on('sudo systemctl daemon-reload'); return visit(); }, { timeout: 100_000, intervals: [3000] }).toBe('200');
    expect(Date.now() - since).toBeLessThan(80_000);
    on('sudo systemctl start nova-core nova-web');
    await expect.poll(() => wish<Wall>(page, 'security.firewall.get', {}).then(() => true, () => false), { timeout: 60_000 }).toBe(true);

    // Confirmed after a new SSH connection: it stays, and the earlier state can be taken back.
    const kept = await wish<Change>(page, 'security.firewall.set', close, door);
    arrive();
    await wish(page, 'security.confirm', { id: kept.id });
    await page.waitForTimeout(70_000);
    expect(visit()).toBe('000');
    const back = await wish<Change>(page, 'security.firewall.restore', { id: kept.id, minutes: 1 }, 'firewall');
    arrive();
    await wish(page, 'security.confirm', { id: back.id });
    expect(visit()).toBe('200');

    // The SSH server: taken back by hand, every file as before.
    const before = sshd();
    const now = await wish<Ssh>(page, 'security.ssh.get', {});
    const hard = await wish<Change>(page, 'security.ssh.set', { passwords: 'refuse', root: 'refuse', methods: now.methods, except: [], rootFrom: [], minutes: 2 }, 'SSH');
    expect(sshd()).toBe('passwordauthentication no\npermitrootlogin no');
    await wish(page, 'security.take-back', { id: hard.id });
    expect(sshd()).toBe(before);

    // A new key gets in; removed, it does not any more.
    on('rm -f /tmp/nv-sec-key /tmp/nv-sec-key.pub && ssh-keygen -q -t ed25519 -N "" -C trial -f /tmp/nv-sec-key');
    const enter = () => on('ssh -i /tmp/nv-sec-key -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null robin@127.0.0.1 echo in 2>/dev/null || echo out').trim();
    expect(enter()).toBe('out');
    await wish(page, 'security.keys.add', { account: 'robin', key: on('cat /tmp/nv-sec-key.pub').trim(), person: '', owner: 'Trial machine', from: [], tunnel: false }, 'robin');
    expect(enter()).toBe('in');
    const mine = (await wish<Keys>(page, 'security.keys.list', {})).keys.find((k) => k.owner === 'Trial machine')!;
    await wish(page, 'security.keys.remove', { fingerprint: mine.fingerprint, account: 'robin' }, 'robin');
    expect(enter()).toBe('out');

    // A block counts at once and ends by hand.
    await wish(page, 'security.blocks.add', { net: visitor, minutes: 10, reason: 'Trial' });
    expect(visit()).toBe('000');
    await wish(page, 'security.blocks.release', { net: visitor });
    expect(visit()).toBe('200');

    for (const [section, text] of [['firewall', 'Open to everyone'], ['outside', 'Make the command'], ['ssh', 'Settings that count now'], ['keys', 'Add a key'], ['blocks', 'Nobody is blocked.']] as const) {
      await page.goto(`${url}/#/security?section=${section}`);
      await expect(page.getByText(text).first(), section).toBeVisible();
    }

    // NOVA is removed while a change waits: the state from before comes back, because nobody could confirm any more.
    await wish<Change>(page, 'security.ssh.set', { passwords: 'refuse', root: 'refuse', methods: now.methods, except: [], rootFrom: [], minutes: 10 }, 'SSH');
    expect(sshd()).toBe('passwordauthentication no\npermitrootlogin no');
    expect(on('sudo nova remove --yes --data delete 2>&1')).toContain('the state from before is back');
    expect(sshd()).toBe(before);
    expect(on('ls /etc/ssh/sshd_config.d /etc/systemd/system | grep -i nova || echo none').trim()).toBe('none');
  } finally {
    on('rm -f /tmp/nv-sec-key /tmp/nv-sec-key.pub; sudo systemctl start nova-core nova-web 2>/dev/null; true');
    clean();
  }
});
