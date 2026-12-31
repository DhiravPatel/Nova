import { screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { onlyPermissions, problems, renderApp } from '@/testing';
import app from './index.ts';
import { dnsOf } from './mock.ts';
import type { Checked } from './types.ts';
import { changed, click, confirm, fails, lastOf, open, sent, type, user } from './domains.fixture.ts';
import { follow } from './Redirects.tsx';
import { pathProblem, tidyName, tidyPath } from './work.tsx';

afterEach(() => vi.useRealTimers());

describe('names and paths', () => {
  it('DOM01: tidies what people paste', () => {
    expect(tidyName(' https://Shop.Example:443/start?x=1#y ')).toEqual({ name: 'shop.example', shown: 'shop.example', www: false });
    expect(tidyName('www.shop.example.')).toEqual({ name: 'shop.example', shown: 'shop.example', www: true });
    expect(tidyName('Bücher.example')).toEqual({ name: 'xn--bcher-kva.example', shown: 'bücher.example', www: false });
    for (const x of ['', 'shop', 'a b.example', '*.shop.example', '-a.example', '192.0.2.4', '2001:db8::1', 'user@shop.example', 'a..example', 'a_b.example', `${'a'.repeat(64)}.example`, 'shop.example;rm', '"><script>.example']) expect(tidyName(x), x).toBeNull();
  });
  it('DOM02 DOM06: takes only clean paths', () => {
    expect(tidyPath('https://shop.example/old?x=1')).toBe('/old');
    expect(tidyPath('https://shop.example')).toBe('/');
    expect(pathProblem('/files/*.pdf')).toBeNull();
    expect(pathProblem('old')).toBe('path.slash');
    for (const x of ['/a b', '/a?b', '/a{b', '/a;b', '/a/../b', '//a', '/a\nb', '/a"b', '/$x']) expect(pathProblem(x), x).toBe('path.signs');
  });
  it('DOM06: computes where a redirect leads', () => {
    expect(follow({ from: '/old', to: '/new', permanent: false }, '/old')).toBe('/new');
    expect(follow({ from: '/old', to: '/new', permanent: false }, '/older')).toBeNull();
    expect(follow({ from: '/blog/*', to: '/news/{rest}', permanent: false }, '/blog/a/b')).toBe('/news/a/b');
  });
});

describe('addresses', () => {
  it('DOM01 DOM12: lists every address with state, target, certificate and requests', async () => {
    const { r } = await open();
    const table = await screen.findByRole('grid', { name: 'Addresses' }).catch(() => screen.getByRole('table', { name: 'Addresses' }));
    expect(within(table).getByText('bücher.example')).toBeTruthy();
    expect(within(table).getByText('Waiting for DNS')).toBeTruthy();
    expect(within(table).getByText('12,480')).toBeTruthy();
    expect(screen.getByText('One address needs your attention.')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await type(/Search addresses/, 'nothing-like-this');
    expect(await screen.findByText('No address matches.')).toBeTruthy();
    await click('Clear the search');
    await user.dblClick(await screen.findByText('shop.example'));
    await waitFor(() => expect(r.params()).toMatchObject({ address: 'shop' }));
    expect(await screen.findByText('shop.example works.')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM01: draws cards on a phone of 320 px', async () => {
    const was = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth');
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 320, 600));
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 320 });
    try {
      await open();
      const list = await screen.findByRole('list', { name: 'Addresses' });
      expect(within(list).getAllByRole('listitem')).toHaveLength(5);
      expect(screen.queryByRole('columnheader')).toBeNull();
      expect(await problems()).toEqual([]);
    } finally {
      rect.mockRestore();
      if (was) Object.defineProperty(HTMLElement.prototype, 'clientWidth', was); else Reflect.deleteProperty(HTMLElement.prototype, 'clientWidth');
    }
  });
  it('DOM01: disconnects with a way back', async () => {
    const { s } = await open({ address: 'shop' });
    await click('Disconnect address');
    expect(await screen.findByText(/shop.example is disconnected/)).toBeTruthy();
    await click('Undo');
    await waitFor(() => expect(lastOf(s, 'domains.disconnect.back')).toEqual({ id: 'shop' }));
  });
  it('DOM01: shows people who may only read no way to change anything', async () => {
    const { s, r } = await open({ address: 'shop' });
    r.unmount();
    onlyPermissions(s, ['domains.read']);
    for (const [part, text] of [[undefined, 'shop.example works.'], ['routes', '/api'], ['redirects', '/old'], ['certificate', 'Issued by'], ['protection', 'Everybody'], ['traffic', 'Popular pages'], ['versions', 'Connected']] as const) {
      const x = await renderApp(app, { params: { address: 'shop', ...(part && { part }) } });
      expect((await screen.findAllByText(text)).length, part).toBeGreaterThan(0);
      expect(screen.queryByRole('button', { name: /^(Add|Import|Remove|Disconnect|Renew|Protect|Redirect |Go back|Show notice|Use the former|Create)/ }), part).toBeNull();
      x.unmount();
    }
    await renderApp(app, { params: { connect: true } });
    expect(await screen.findByText('You may look at addresses, but not connect any.')).toBeTruthy();
  });
  it('NOT-FOUND: an address that is gone says so', async () => {
    await open({ address: 'gone' });
    expect(await screen.findByText(/does not exist/)).toBeTruthy();
  });
});

describe('connect', () => {
  it('DOM01: connects a name with other letters and shows what is on the way', async () => {
    const { s, r } = await open({ connect: true, project: 'shop' });
    await click('shop.example');
    expect((screen.getByLabelText(/^Name/) as HTMLInputElement).value).toBe('shop.example');
    await type(/^Name/, 'https://Müsli.example/start');
    expect(await screen.findByText('xn--msli-0ra.example')).toBeTruthy();
    expect(await screen.findByText('No record yet')).toBeTruthy();
    expect(screen.getAllByText('198.51.100.4').length).toBeGreaterThan(0);
    expect(screen.getByRole('button', { name: 'Copy Value' })).toBeTruthy();
    expect(screen.getByText('How to do it at Example DNS')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Connect müsli.example');
    await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
    await waitFor(() => expect(lastOf(s, 'domains.connect')).toEqual({ name: 'xn--msli-0ra.example', www: 'redirect', main: 'name', target: { kind: 'app', project: 'shop', service: 'web' }, project: 'shop' }));
    await waitFor(() => expect(r.params()['address']).toBeTruthy());
    expect(await screen.findByText('On the way')).toBeTruthy();
  });
  it('DOM01: a used name shows its present target and can be moved', async () => {
    const { s } = await open({ connect: true });
    await type(/^Name/, 'shop.example');
    expect(await screen.findByText('shop.example is already used on this server.')).toBeTruthy();
    expect(screen.getByText('It leads to web of shop.')).toBeTruthy();
    await click('Move shop.example here');
    await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
    await waitFor(() => expect(lastOf(s, 'domains.connect')).toMatchObject({ move: true }));
  });
  it('DOM01 DOM10: a name of another web server leads to Found', async () => {
    const { r } = await open({ connect: true });
    await type(/^Name/, 'intranet.example');
    expect(await screen.findByText(/Another web server on this server answers it/)).toBeTruthy();
    await click('Show it under Found');
    expect(r.params()).toMatchObject({ tab: 'found' });
  });
  it('DOM01: proposes www only for a domain by itself, as the server sees it', async () => {
    await open({ connect: true }, 'ready', changed<Checked>('domains.check', (x) => ({ ...x, www: true })));
    await type(/^Name/, 'shop.co.example');
    await waitFor(() => expect((screen.getByRole('radio', { name: /^Both, and www.shop.co.example leads/ })).getAttribute('aria-checked')).toBe('true'));
  });
  it('DOM01: refuses what is no name before the server is asked', async () => {
    const { s } = await open({ connect: true });
    await type(/^Name/, 'not a name');
    await user.tab();
    expect(await screen.findByText('Enter a full name, such as shop.example.')).toBeTruthy();
    expect(sent(s, 'domains.check')).toHaveLength(0);
  });
  it.each(['none', 'watch'] as const)('DOM01 DOM10: offers the entrance first (%s)', async (how) => {
    await open({ connect: true }, how);
    expect(await screen.findByRole('heading', { name: 'The entrance' })).toBeTruthy();
    expect(screen.queryByLabelText(/^Name/)).toBeNull();
  });
});

describe('DNS', () => {
  it('DOM-01-E1 DOM-01-E2: shows the wrong record beside the right one, and the leftover IPv6', async () => {
    await open({ address: 'books', part: 'dns' });
    expect(await screen.findByText('“xn--bcher-kva.example” leads to 203.0.113.9, but this server is 198.51.100.4.')).toBeTruthy();
    const card = screen.getByRole('region', { name: 'Record A for xn--bcher-kva.example' });
    expect(within(card).getByText('203.0.113.9')).toBeTruthy();
    expect(within(card).getByText('198.51.100.4')).toBeTruthy();
    expect(within(screen.getByRole('region', { name: /^Record AAAA/ })).getByText(/Remove this record AAAA/)).toBeTruthy();
    await click('Who gives which answer');
    expect(screen.getByText('Responsible name servers')).toBeTruthy();
    expect(screen.getByText('Did not answer')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM-01-E2: shows the text of the server', async () => {
    await open({ address: 'books', part: 'dns' }, 'ready', (api) => api.handle('domains.dns', () => ({ ...dnsOf('books.example', 'wrong'), problem: { code: 'DOM-01-E2', message: 'There is also an IPv6 record that leads to another server.', next: 'Remove it, or enter the address of this server.' } })));
    expect(await screen.findByText('There is also an IPv6 record that leads to another server.')).toBeTruthy();
    expect(screen.getByText('Remove it, or enter the address of this server.')).toBeTruthy();
  });
  it('DOM-01-E3: says how long patience is needed', async () => {
    await open({ address: 'books', part: 'dns' }, 'ready', (api) => api.handle('domains.dns', () => dnsOf('books.example', 'spreading')));
    expect(await screen.findByText(/The new record is not visible everywhere/)).toBeTruthy();
    expect(screen.getByText(/^Visible everywhere at about .+, in (39|40) min/)).toBeTruthy();
  });
  it('DOM01: explains a protective service and an unknown state', async () => {
    const { r } = await open({ address: 'books', part: 'dns' }, 'ready', (api) => api.handle('domains.dns', () => dnsOf('books.example', 'shield')));
    expect(await screen.findByText('Behind a protective service')).toBeTruthy();
    expect(screen.getByText(/^Cloudflare stands in front of this server/)).toBeTruthy();
    r.unmount();
    await open({ address: 'books', part: 'dns' }, 'ready', fails('domains.dns', 'DOM-DNS-SILENT', 'The name servers do not answer right now.', { next: 'NOVA asks again by itself.' }));
    expect(await screen.findByText('Leads elsewhere')).toBeTruthy();
  });
  it('DOM01: asks again every 15 seconds', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { s } = await open({ address: 'books', part: 'dns' });
    await screen.findByText('Leads elsewhere');
    const n = sent(s, 'domains.dns').length;
    await screen.findByRole('button', { name: 'Ask now' }).then((b) => b.click());
    await waitFor(() => expect(sent(s, 'domains.dns').length).toBeGreaterThan(n));
    const m = sent(s, 'domains.dns').length;
    await vi.advanceTimersByTimeAsync(16_000);
    await waitFor(() => expect(sent(s, 'domains.dns').length).toBeGreaterThan(m));
  });
});

describe('notice page', () => {
  it('DOM02: begins and ends the notice page', async () => {
    const { s } = await open({ address: 'shop' });
    await click('Show notice page');
    await type(/^Text for visitors/, 'Back at six.');
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Show notice page' }));
    await confirm('Show notice page');
    await waitFor(() => expect(lastOf(s, 'domains.notice.set')).toEqual({ id: 'shop', name: 'shop.example', notice: 'maintenance', text: 'Back at six.' }));
    expect(await screen.findByText('Visitors see the notice page now.')).toBeTruthy();
    await click('End notice page');
    await confirm('End notice page');
    await waitFor(() => expect(lastOf(s, 'domains.notice.set')).toMatchObject({ notice: 'none' }));
  });
});
