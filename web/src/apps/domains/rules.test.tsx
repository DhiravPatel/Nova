import { screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { problems, startFeeds } from '@/testing';
import type { MockApi } from '@/mock';
import type { Authority, Details, TableRead } from './types.ts';
import { changed, click, confirm, fails, lastOf, open, sent, type, user } from './domains.fixture.ts';

const dialog = () => within(screen.getByRole('dialog'));
/** Blobs do not survive the copy that the mock makes in jsdom, so the answer is given here. */
const table = (r: Partial<TableRead>) => (api: MockApi) => api.handle('domains.redirects.read', () => ({ redirects: 2, problems: [], loops: [], sample: [{ from: '/a', to: '/b', permanent: false }], token: 'table1', ...r }));

describe('routes', () => {
  it('DOM02: shows the order, what each target is, and explains an address', async () => {
    await open({ address: 'shop', part: 'routes' });
    const list = await screen.findByRole('list', { name: 'Routes in the order in which they are tried' });
    await waitFor(() => expect(within(list).getAllByRole('listitem')[0]!.textContent).toContain('/api'));
    expect(within(list).getByText('Does not answer')).toBeTruthy();
    await type(/^Address or path/, '/api/users');
    await click('Try');
    expect(await screen.findByText('http://127.0.0.1:3000/users')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM02: adds a route with an example of what the target receives', async () => {
    const { s } = await open({ address: 'shop', part: 'routes' });
    await click('Add route');
    await type(/^Path/, 'https://shop.example/docs');
    await click(/^Pass the path on without its beginning/, 'checkbox');
    expect(dialog().getByText('/start')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Save routes');
    await confirm('Save routes');
    await waitFor(() => expect((lastOf(s, 'domains.routes.set') as { routes: unknown[] }).routes.at(-1)).toMatchObject({ path: '/docs', strip: true, target: { kind: 'app' } }));
    expect(await screen.findByText('The route /docs works.')).toBeTruthy();
  });
  it('DOM-02-E1: names the project of a silent port and saves it anyway on wish', async () => {
    const { s } = await open({ address: 'shop', part: 'routes' });
    await click('Change the route /api');
    await click(/^Where does it lead\?/, 'combobox');
    await click('Port', 'option');
    await type(/^Port on this server/, '4000');
    await click('Save routes');
    await confirm('Save routes');
    expect(await screen.findByText('Nothing answers on port 4000.')).toBeTruthy();
    expect(screen.getByText('This port is reserved for the project website.')).toBeTruthy();
    await click('Save it anyway');
    await confirm('Save routes');
    await waitFor(() => expect(lastOf(s, 'domains.routes.set')).toMatchObject({ anyway: true }));
  });
  it('DOM-02-E2: shows which of two equal rules wins', async () => {
    await open({ address: 'shop', part: 'routes' });
    await click('Add route');
    await type(/^Path/, '/api');
    expect(await screen.findByText('These two rules match the same addresses.')).toBeTruthy();
    expect(await screen.findByText('/api wins. The other rule is not asked for these addresses.')).toBeTruthy();
    await click('Save routes');
    await confirm('Save routes');
    expect(await screen.findByText('The one that wins is shown.')).toBeTruthy();
  });
  it('DOM02: refuses a path with signs that mean something to a web server', async () => {
    const { s } = await open({ address: 'shop', part: 'routes' });
    await click('Add route');
    await type(/^Path/, '/a{b};');
    await click('Save routes');
    expect(await screen.findByText(/^A path has no spaces/)).toBeTruthy();
    expect(sent(s, 'domains.routes.set')).toHaveLength(0);
  });
});

describe('redirects', () => {
  it('DOM06: adds one, shows where it leads, and takes it back', async () => {
    const { s } = await open({ address: 'shop', part: 'redirects', from: '/old-catalogue.html' });
    await type(/^To/, '/catalogue');
    expect(await screen.findByText('/catalogue', { selector: 'span' })).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Save redirects');
    await confirm('Save redirects');
    await waitFor(() => expect(lastOf(s, 'domains.redirects.set')).toEqual({ id: 'shop', name: 'shop.example', add: [{ from: '/old-catalogue.html', to: '/catalogue', permanent: false }], remove: [] }));
    await click('Undo');
    await waitFor(() => expect(lastOf(s, 'domains.redirects.set')).toEqual({ id: 'shop', name: 'shop.example', add: [], remove: ['/old-catalogue.html'] }));
  });
  it('DOM-06-E1: marks the rules of a circle', async () => {
    await open({ address: 'shop', part: 'redirects' });
    await click('Add redirect');
    await type(/^From/, '/new');
    await type(/^To/, '/old');
    await click('Save redirects');
    await confirm('Save redirects');
    expect(await screen.findByText('This rule would send visitors in a circle.')).toBeTruthy();
    expect(screen.getByText('Change one of the marked rules.')).toBeTruthy();
    expect(screen.getAllByRole('listitem').map((x) => x.textContent)).toEqual(expect.arrayContaining(['/new', '/old']));
  });
  it('DOM06: warns before a permanent redirect', async () => {
    await open({ address: 'shop', part: 'redirects' });
    await click('Add redirect');
    await click(/^Permanent/, 'switch');
    expect(await screen.findByText(/^Browsers remember a permanent redirect/)).toBeTruthy();
  });
  it('DOM06: reads a table, shows it, and only then replaces the list', async () => {
    const { s } = await open({ address: 'shop', part: 'redirects' }, 'ready', table({ problems: [{ line: 3, text: 'no line at all here' }] }));
    await click('Import a table');
    await type(/^Or paste the lines/, '/a /b\n/c;/d\nno line at all here');
    await click('Read table');
    expect(await screen.findByText('2 redirects were understood.')).toBeTruthy();
    expect(screen.getByText('Line 3: no line at all here')).toBeTruthy();
    expect(screen.getByText('They replace the present 3.')).toBeTruthy();
    expect(sent(s, 'domains.redirects.set')).toHaveLength(0);
    expect(await problems()).toEqual([]);
    await click('Store 2 redirects');
    await confirm('Save redirects');
    await waitFor(() => expect(lastOf(s, 'domains.redirects.set')).toMatchObject({ token: 'table1' }));
  });
  it('DOM06: does not store a table with circles', async () => {
    await open({ address: 'shop', part: 'redirects' }, 'ready', table({ loops: ['/a', '/b'] }));
    await click('Import a table');
    await type(/^Or paste the lines/, '/a /b\n/b /a');
    await click('Read table');
    expect(await screen.findByText('2 rules would send visitors in a circle.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Store 2 redirects' }).getAttribute('aria-disabled') ?? String((screen.getByRole('button', { name: 'Store 2 redirects' }) as HTMLButtonElement).disabled)).toBe('true');
  });
});

describe('versions', () => {
  it('DOM02: goes back to an earlier version', async () => {
    const { s } = await open({ address: 'shop', part: 'versions' });
    await click('Go back to this: Connected');
    expect(await problems()).toEqual([]);
    await confirm('Go back to this');
    await waitFor(() => expect(lastOf(s, 'domains.versions.back')).toEqual({ id: 'shop', name: 'shop.example', version: 1 }));
  });
});

describe('certificate', () => {
  it('DOM-03-E1: names the reason, the present end, and renews', async () => {
    const { s } = await open({ address: 'old', part: 'certificate' });
    const end = startFeeds();
    expect(await screen.findByText('The authority could not open the test address.')).toBeTruthy();
    expect(screen.getByText(/^The present certificate stays valid until/)).toBeTruthy();
    expect(screen.getByText('3 failed attempts')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Renew now');
    await waitFor(() => expect(lastOf(s, 'domains.certificate.renew')).toEqual({ id: 'old' }));
    await waitFor(() => expect(screen.queryByText('The authority could not open the test address.')).toBeNull());
    end();
  });
  it('DOM-03-E2 DOM-03-E3: shows the time of the next attempt and the record that is missing', async () => {
    const bad = (problem: object) => changed<Details>('domains.get', (d) => ({ ...d, address: { ...d.address, certificate: { ...d.address.certificate!, state: 'failing', problem: problem as never } } }));
    const { r } = await open({ address: 'shop', part: 'certificate' }, 'ready', bad({ code: 'DOM-03-E2', message: 'The authority has reached its limit for this domain.', next: 'NOVA tries again at the time shown here.', data: { again: '2027-01-02T10:00:00Z' } }));
    expect(await screen.findByText('The authority has reached its limit for this domain.')).toBeTruthy();
    expect(screen.getByText(/^The next attempt is on/)).toBeTruthy();
    r.unmount();
    await open({ address: 'shop', part: 'certificate' }, 'ready', bad({ code: 'DOM-03-E3', message: 'The domain allows only other authorities.', next: 'The record that is needed is shown.', data: { name: 'shop.example', allowed: ['letsencrypt.org'] } }));
    expect(await screen.findByText('shop.example CAA 0 issue "letsencrypt.org"')).toBeTruthy();
  });
  it('DOM03: takes the former certificate again', async () => {
    const { s } = await open({ address: 'shop', part: 'certificate' });
    await click('Use the former one again');
    await waitFor(() => expect(lastOf(s, 'domains.certificate.back')).toEqual({ id: 'shop' }));
    expect(await screen.findByText('The former certificate is in use again.')).toBeTruthy();
  });
  it('DOM03: saves an authority of a company and never shows its secret', async () => {
    const { s } = await open({ tab: 'certificates' });
    await click(/^Another authority/, 'radio');
    await type(/^Directory address/, 'http://ca.example/dir');
    await click('Save authority');
    expect(await screen.findByText('Enter a full address that begins with https://.')).toBeTruthy();
    expect(sent(s, 'domains.authority.set')).toHaveLength(0);
    await type(/^Directory address/, 'https://ca.example/dir');
    await click('Access data of the authority');
    await type(/^Key ID/, 'kid1');
    await type(/^Secret key/, 'c2VjcmV0');
    expect(await problems()).toEqual([]);
    await click('Save authority');
    await waitFor(() => expect(lastOf(s, 'domains.authority.set')).toEqual({ authority: 'own', contact: 'robin@example.org', directory: 'https://ca.example/dir', keyId: 'kid1', keyMac: 'c2VjcmV0' } satisfies Authority & { keyMac: string }));
    await waitFor(() => expect((screen.getByLabelText(/^Secret key/, { selector: 'input' }) as HTMLInputElement).value).toBe(''));
  });
});

describe('protection', () => {
  it('DOM-08-E1: warns of a side door, a second sign-in and the tunnel', async () => {
    await open({ address: 'tools', part: 'protection' });
    expect(await screen.findByText('There is a side door.')).toBeTruthy();
    expect(screen.getByText('0.0.0.0:3001')).toBeTruthy();
    expect(screen.getByText('People will have to sign in twice.')).toBeTruthy();
    expect(screen.getByText('Only people with a tunnel to this server can sign in.')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM08: protects an address with roles and open paths', async () => {
    const { s } = await open({ address: 'shop', part: 'protection' });
    await click(/^People of NOVA/, 'radio');
    await click('Developer', 'checkbox');
    await type(/^Open paths/, '/webhooks\n/a b');
    await click('Protect address');
    expect(await screen.findByText(/^A path has no spaces/)).toBeTruthy();
    await type(/^Open paths/, '/webhooks');
    await click('Protect address');
    await confirm('Protect address', 'shop.example');
    await waitFor(() => expect(lastOf(s, 'domains.protection.set')).toEqual({ id: 'shop', name: 'shop.example', kind: 'people', roles: ['Owner', 'Administrator', 'Developer'], people: [], open: ['/webhooks'], passName: false }));
    expect(await screen.findByText('shop.example is protected.')).toBeTruthy();
  });
  it('DOM08: asks for a long password and warns before protection ends', async () => {
    const { s } = await open({ address: 'tools', part: 'protection' });
    await click(/^Everybody with a password/, 'radio');
    await type(/^Password/, 'short');
    await click('Protect address');
    expect(await screen.findByText('Use at least 8 characters.')).toBeTruthy();
    await click('Everybody', 'radio');
    expect(screen.getByText('Without protection, the application stands open.')).toBeTruthy();
    await click('Remove protection');
    await confirm('Remove protection', 'tools.example');
    await waitFor(() => expect(lastOf(s, 'domains.protection.set')).toMatchObject({ kind: 'none', open: [], roles: [] }));
  });
  it('DOM-08-E2: wants encryption first', async () => {
    await open({ address: 'books', part: 'protection' });
    await click(/^People of NOVA/, 'radio');
    expect(await screen.findByText('Passwords would be readable on the way.')).toBeTruthy();
    const b = screen.getByRole('button', { name: 'Protect address' });
    expect(b.getAttribute('aria-disabled') ?? String((b as HTMLButtonElement).disabled)).toBe('true');
  });
  it('DOM-08-E2: also shows it when only the server knows', async () => {
    await open({ address: 'shop', part: 'protection' }, 'ready', fails('domains.protection.set', 'DOM-08-E2', 'Passwords would be readable on the way.', { next: 'Encryption is switched on first.' }));
    await click(/^People of NOVA/, 'radio');
    await click('Protect address');
    expect(await screen.findByText('Encryption is switched on first.')).toBeTruthy();
  });
  it('DOM08: Apache cannot ask, and says so', async () => {
    await open({ address: 'shop', part: 'protection' }, 'ready', (api) => api.handle('domains.protection.look', () => ({ ownSignIn: false, sideDoors: [], hints: ['no-gate'], home: '', tunnel: false, able: false })));
    await click(/^People of NOVA/, 'radio');
    expect((await screen.findAllByText('This web server cannot protect addresses.')).length).toBeGreaterThan(0);
  });
  it('DOM08: shows a token once', async () => {
    const { s } = await open({ address: 'tools', part: 'protection' });
    await click('Create token');
    await type(/^Name/, 'Build');
    await user.click(dialog().getByRole('button', { name: 'Create token' }));
    await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
    expect(await screen.findByText('Nova-Gate-Token: ngt_example_7Qm2')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('I have stored it');
    await waitFor(() => expect(screen.queryByText(/ngt_example/)).toBeNull());
    await click('End the token Build');
    await waitFor(() => expect(lastOf(s, 'domains.protection.token.end')).toEqual({ id: 'tools', token: 't2' }));
  });
});

describe('traffic', () => {
  it('DOM12: shows numbers, graphs, pages and missing pages', async () => {
    const { s, r } = await open({ address: 'shop', part: 'traffic' });
    expect(await screen.findByText('Usual answer time')).toBeTruthy();
    expect(screen.getByText('in the busiest minute')).toBeTruthy();
    expect(screen.getByText('The dashed line marks a release.')).toBeTruthy();
    expect(screen.getByText('/reports/year')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('7 days', 'radio');
    await waitFor(() => expect(lastOf(s, 'domains.traffic')).toEqual({ id: 'shop', period: 'week' }));
    await click('Redirect this: /old-catalogue.html');
    await waitFor(() => expect(r.params()).toMatchObject({ part: 'redirects', from: '/old-catalogue.html' }));
  });
  it('DOM-12-E1: offers to switch recording on', async () => {
    const { s } = await open({ address: 'old', part: 'traffic' });
    expect(await screen.findByText('This address does not record requests.')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Record requests');
    await waitFor(() => expect(lastOf(s, 'domains.record.set')).toEqual({ id: 'old', on: true }));
  });
});
