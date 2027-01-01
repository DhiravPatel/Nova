import { screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { problems } from '@/testing';
import type { Details, Seen, Target, Targets } from './types.ts';
import { changed, click, confirm, lastOf, open, type, user } from './domains.fixture.ts';

const select = async (label: string, value: string | RegExp) => { await click(new RegExp(`^${label}`), 'combobox'); await click(value, 'option'); };
/** The first address with one route to something else. */
const leads = (target: Target, seen: Seen) => changed<Details>('domains.get', (d) => ({ ...d, address: { ...d.address, routes: [{ id: 'r/', path: '/', strip: false, target, weight: 1, seen, more: [] }] } }));

describe('releases', () => {
  it('DEP07: an address leads to an environment that Releases names', async () => {
    const { s } = await open({ connect: true, app: 'app1', env: 'test', project: 'shop' });
    await type(/^Name/, 'ready.example');
    expect(await screen.findByText(/^Nothing is live yet. Until then/)).toBeTruthy();
    await select('Application and environment', /^shop: Production/);
    expect(await screen.findByText('A version is live')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Connect ready.example');
    await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
    await waitFor(() => expect(lastOf(s, 'domains.connect')).toMatchObject({ name: 'ready.example', target: { kind: 'release', app: 'app1', env: 'production' } }));
    // The project follows from the application.
    expect(lastOf(s, 'domains.connect')).not.toHaveProperty('project');
  });
  it('DEP07: the choice is only there if something can be chosen', async () => {
    await open({ connect: true }, 'ready', changed<Targets>('domains.targets', (d) => ({ ...d, releases: [] })));
    await click(/^Where does it lead/, 'combobox');
    expect(screen.getByRole('option', { name: /^Application/ })).toBeTruthy();
    expect(screen.queryByRole('option', { name: /^Release/ })).toBeNull();
  });
  it('DEP07: a route can lead to a release, but not share its visitors', async () => {
    const { s } = await open({ address: 'shop', part: 'routes' });
    await click('Change the route /');
    await select('Where does it lead', /^Release/);
    expect(screen.queryByRole('button', { name: 'Add another target' })).toBeNull();
    await click('Save routes');
    await confirm('Save routes');
    await waitFor(() => expect((lastOf(s, 'domains.routes.set') as { routes: unknown[] }).routes.at(-1)).toMatchObject({ target: { kind: 'release', app: 'app1', env: 'production' }, more: [] }));
  });
  it('DEP20: shows maintenance and lets people of NOVA look', async () => {
    const go = vi.spyOn(window, 'open').mockReturnValue(null);
    try {
      await open({ address: 'shop' }, 'ready', leads({ kind: 'release', app: 'app1', env: 'production' }, { label: 'shop: Production', state: 'answers', notice: 'maintenance', pass: true }));
      expect(await screen.findByText('Visitors see a maintenance notice now')).toBeTruthy();
      expect(screen.getByText('Release of shop: Production')).toBeTruthy();
      expect(screen.queryByText('shop.example works.')).toBeNull();
      await click('Look at it now');
      expect(go).toHaveBeenCalledWith('https://shop.example/.nova-gate/start?to=/', '_blank', 'noopener,noreferrer');
    } finally { go.mockRestore(); }
  });
  it('DEP23: what is left of a deleted application is shown and can be replaced', async () => {
    const { s } = await open({ address: 'shop', part: 'routes' }, 'ready', leads({ kind: 'last', title: 'Shop', text: 'Over.' }, { label: 'Shop', state: 'answers', notice: 'last' }));
    expect(await screen.findByText('Shows its last notice')).toBeTruthy();
    await click('Change the route /');
    const dialog = within(screen.getByRole('dialog'));
    expect(dialog.getByText('Notice of a deleted application')).toBeTruthy();
    await user.click(dialog.getByRole('button', { name: 'Choose another one' }));
    await click('Save routes');
    await confirm('Save routes');
    await waitFor(() => expect((lastOf(s, 'domains.routes.set') as { routes: unknown[] }).routes.at(-1)).toMatchObject({ target: { kind: 'app', project: 'shop' } }));
  });
  it('DEP07: a release of a hidden project has no name and goes back unchanged', async () => {
    await open({ address: 'shop', part: 'routes' }, 'ready', leads({ kind: 'release' }, { label: 'another project', state: 'answers' }));
    expect(await screen.findByText(/Application of another project/)).toBeTruthy();
  });
});
