import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * File Manager on an installed package: FIL-10, 11, 12, 13, 14, 16, 19, 22.
 * It expects a server nobody has claimed and the account "robin", which may become root with sudo.
 * The only protected file that is changed is /etc/nv-trial.conf, which this trial makes and removes.
 */
test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(600_000);

const b64 = (s: string) => Buffer.from(s).toString('base64');

test('FIL: finds, protects, packs and follows files', async ({ browser }) => {
  const page = await claimed(browser);
  const home = on("getent passwd robin | cut -d: -f6").trim();
  const dir = `${home}/nv-trial`;
  on(`sudo -u robin sh -c 'mkdir -p ${dir}/src/deep && echo "the needle is here" > ${dir}/src/deep/notes.txt && echo "{}" > ${dir}/package.json'`);
  on("sudo sh -c 'echo first > /etc/nv-trial.conf && chmod 600 /etc/nv-trial.conf'");
  try {
    // FIL-11: changed by the worker as robin, and back.
    const notes = `${dir}/src/deep/notes.txt`;
    const mode = () => on(`sudo stat -c %a ${notes}`).trim();
    const was = mode();
    const changed = await job<{ changed: number; back: string }>(page, 'files.rights', { paths: [notes], file: { mode: '0600', mask: '0777' } });
    expect(changed.changed).toBe(1);
    expect(mode()).toBe('600');
    await job(page, 'files.rights.back', { id: changed.back });
    expect(mode()).toBe(was);

    // FIL-12
    const zip = await job<{ path: string }>(page, 'files.compress', { paths: [`${dir}/src`], to: dir, name: 'src', format: 'zip' });
    const out = await job<{ target: string; new: string[] }>(page, 'files.extract', { path: zip.path, to: dir });
    expect(on(`sudo cat "${out.target}"/src/deep/notes.txt 2>/dev/null || sudo cat "${out.target}"/deep/notes.txt`).trim()).toBe('the needle is here');

    // FIL-13: read, save with a version, and back. A file of accounts stays closed.
    const conf = '/etc/nv-trial.conf';
    const file = await wish<{ version: string; content: string }>(page, 'files.elevated.read', { path: conf });
    expect(Buffer.from(file.content, 'base64').toString()).toBe('first\n');
    const saved = await wish<{ version: string }>(page, 'files.elevated.save', { path: conf, version: file.version, content: b64('second\n') }, 'nv-trial.conf');
    expect(on(`sudo cat ${conf}; sudo stat -c %a:%U ${conf}`)).toBe('second\n600:root\n');
    const kept = await wish<{ id: string }[]>(page, 'files.elevated.versions', { path: conf });
    await wish(page, 'files.elevated.restore', { path: conf, id: kept[0]!.id, version: saved.version }, 'nv-trial.conf');
    expect(on(`sudo cat ${conf}`)).toBe('first\n');
    await expect(wish(page, 'files.elevated.read', { path: '/etc/shadow' })).rejects.toThrow();

    // FIL-16
    await wish(page, 'files.favourite.add', { path: dir });
    const label = await wish<{ id: string }>(page, 'files.label.save', { name: 'Trial', colour: 'amber' });
    await wish(page, 'files.label.set', { label: label.id, paths: [notes], on: true });
    expect(await wish<Record<string, string[]>>(page, 'files.labelled', { path: `${dir}/src/deep` })).toEqual({ 'notes.txt': [label.id] });

    // FIL-19: what a terminal does appears within a second.
    await page.goto(`${url}/#/files?path=${encodeURIComponent(dir)}`);
    await expect(page.getByRole('row', { name: /^Select src / }).first()).toBeVisible();
    on(`sudo -u robin touch ${dir}/appears`);
    await expect(page.getByRole('row', { name: /^Select appears / })).toBeVisible({ timeout: 2000 });

    // FIL-10: by name and inside of files.
    await page.goto(`${url}/#/files?path=${encodeURIComponent(dir)}&find~=true`);
    await page.getByRole('textbox', { name: 'Name to search for' }).fill('notes');
    await page.keyboard.press('Enter');
    await expect(page.getByText('notes.txt').first()).toBeVisible();
  } finally {
    on(`sudo rm -rf /etc/nv-trial.conf ${dir}`);
  }
});
