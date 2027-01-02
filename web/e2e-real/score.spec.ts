import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Score, sign-ins, accounts, weaknesses, exposed secrets and the cloud on an installed package (SEC-01, 07, 08, 10, 12, CLD-01, 10).
 * It expects a server that can be thrown away, that nobody has claimed, and the account "robin".
 * NOVA_SSH is any account that signs in by SSH with a key and may use sudo.
 * It asks no public list and no provider: the consent for the lists stays off, and the cloud identity (SEC-17) needs a machine that has one.
 */
interface Point { key: string; check: string; severity: string }
interface Score { at: string; score?: number; open: Point[]; aside: Point[]; lower: Point[]; missing: { name: string }[]; checks: number; fine: string[] }
interface Visits { visits: { kind: string; account: string; marks: string[] }[]; trouble: string }
interface Accounts { accounts: { name: string; strong: string[]; ended: boolean; marks: string[] }[]; rules: { name: string; missing: boolean }[]; changes: { id: string; account: string }[] }
interface Finds { finds: { id: string; path: string; who: string; state: string; mine: boolean; kinds: string[] }[] }
interface Weak { at: string; compared: number; settings: { outside: boolean }; entries: unknown[] }

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(900_000);

const account = 'nvtrial', second = 'nvtrial2', rule = '/etc/sudoers.d/nv-trial', folder = '/home/robin/nv-trial', word = 'kT7vQ2mZx9Lr4Wp8';
const clean = () => on(`sudo rm -f ${rule}; sudo rm -rf ${folder}; sudo userdel -r ${account} 2>/dev/null; sudo userdel -r ${second} 2>/dev/null; true`);

test('SEC: score, sign-ins, accounts, secrets, weaknesses and the emergency sheet', async ({ browser }) => {
  clean();
  const home = on('sudo stat -c %a /home/robin').trim();
  const page = await claimed(browser);
  try {
    // SEC-12: a new administrator and a rule for a name that does not exist are seen; the lock counts at once and can be taken back.
    // NOVA never locks the last administrator, and the account of NOVA_SSH may have a number of the system, so there are two.
    on(`sudo useradd -m -s /bin/bash -G sudo ${second} && sudo useradd -m -s /bin/bash -G sudo ${account} && echo '${account}:${word}' | sudo chpasswd`);
    on(`echo 'nv-nobody ALL=(ALL) NOPASSWD: /usr/bin/vim' | sudo tee ${rule} >/dev/null && sudo chmod 0440 ${rule} && sudo visudo -cq`);
    const read = () => wish<Accounts>(page, 'security.accounts.list', { show: 'all' });
    const all = await read();
    expect(all.accounts.find((a) => a.name === account)?.strong).toContain('sudo');
    expect(all.rules.some((r) => r.name === 'nv-nobody' && r.missing)).toBe(true);
    expect(JSON.stringify(all)).not.toContain('$y$'); // no digest of a password
    await wish(page, 'security.accounts.lock', { account }, account);
    expect(on(`sudo chage -l ${account} | grep 'Account expires'`)).not.toContain('never');
    const locked = await read();
    expect(locked.accounts.find((a) => a.name === account)?.ended).toBe(true);
    await wish(page, 'security.accounts.back', { id: locked.changes.find((c) => c.account === account)!.id, account }, account);
    expect(on(`sudo chage -l ${account} | grep 'Account expires'`)).toContain('never');

    // SEC-07: the SSH connections of this trial and the use of sudo appear within some minutes.
    await expect.poll(async () => {
      const v = await wish<Visits>(page, 'security.signins.list', { show: 'successful', period: 'day', person: '' });
      expect(v.trouble).toBe('');
      return ['ssh', 'raise', 'nova'].filter((k) => v.visits.some((x) => x.kind === k)).length;
    }, { timeout: 300_000, intervals: [10_000] }).toBe(3);

    // SEC-10: a file that every account can read is found without its value, closed, and opened again.
    on(`sudo -u robin sh -c 'mkdir -p ${folder} && chmod 755 /home/robin ${folder} && cat > ${folder}/.env && chmod 644 ${folder}/.env'`, `DB_PASSWORD=${word}\n`);
    await job(page, 'security.secrets.scan', { where: ['home'] });
    const finds = await wish<Finds>(page, 'security.secrets.get', {});
    const mine = finds.finds.find((f) => f.path === `${folder}/.env`)!;
    expect(mine).toMatchObject({ who: 'accounts', state: 'open', mine: true });
    expect(JSON.stringify(finds)).not.toContain(word);
    await wish(page, 'security.secrets.close', { id: mine.id });
    expect(on(`sudo stat -c %a ${folder}/.env`).trim()).toBe('600');
    await wish(page, 'security.secrets.back', { id: mine.id });
    expect(on(`sudo stat -c %a ${folder}/.env`).trim()).toBe('644');
    expect(on(`sudo journalctl -u nova-core --since -10min --no-pager | grep -c ${word} || true`).trim()).toBe('0');

    // SEC-08: compares with the system's own list and asks nobody outside.
    await job(page, 'security.weak.check', {});
    const weak = await wish<Weak>(page, 'security.weak.get', {});
    expect(weak).toMatchObject({ settings: { outside: false }, compared: 0 });
    expect(weak.at).not.toBe('');

    // SEC-01: the check ends, every check is accounted for, and the points of this trial are in the list.
    const began = Date.now();
    await job(page, 'security.score.check', {});
    expect(Date.now() - began).toBeLessThan(120_000);
    const score = await wish<Score>(page, 'security.score.get', {});
    expect(score.missing.map((m) => m.name).filter((n) => ['accounts', 'sudo', 'secrets', 'signins', 'weaknesses', 'ssh', 'keys', 'door-open'].includes(n))).toEqual([]);
    const points = [...score.open, ...score.lower];
    for (const check of ['sudo-dangling', 'secret-readable']) expect(points.some((p) => p.check === check), check).toBe(true);
    const one = score.open.find((p) => p.check === 'secret-readable')!;
    const until = new Date(Date.now() + 30 * 86_400_000).toISOString().slice(0, 10);
    await wish(page, 'security.score.aside', { key: one.key, until, reason: 'Trial' });
    expect((await wish<Score>(page, 'security.score.get', {})).aside.some((p) => p.key === one.key)).toBe(true);
    await wish(page, 'security.score.aside-off', { key: one.key, until: '', reason: '' });

    // CLD: an unknown provider claims nothing, and the sheet holds no password.
    const machine = await wish<{ provider: string; self?: object }>(page, 'cloud.get', {});
    if (!machine.provider) expect(machine.self).toBeUndefined();
    expect(JSON.stringify(await wish(page, 'cloud.rescue.get', {}))).not.toContain(word);

    for (const [section, text] of [['score', 'Do these first'], ['signins', 'Who came in through NOVA'], ['accounts', 'Who may become root'], ['weaknesses', 'What was compared'], ['secrets', 'Others can read these']] as const) {
      await page.goto(`${url}/#/security?section=${section}`);
      await expect(page.getByText(text).first(), section).toBeVisible();
    }
    await page.goto(`${url}/#/cloud?tab=rescue`);
    await expect(page.getByText('This sheet contains no secrets', { exact: false })).toBeVisible();
  } finally {
    clean();
    on(`sudo chmod ${home} /home/robin`);
  }
});
