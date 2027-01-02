import { screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { problems, setDesktop, startFeeds } from '@/testing';
import { changed, click, confirm, fails, lastOf, open, sent } from './domains.fixture.ts';
import type { Overview } from './types.ts';

const over = (change: (o: Overview) => Partial<Overview>) => changed<Overview>('domains.overview', (o) => ({ ...o, ...change(o) }));
let end = () => {};
const plainDesktop = { open: vi.fn(), apps: () => [] };
beforeEach(() => setDesktop(plainDesktop as never));
afterEach(() => { end(); end = () => {}; });

describe('entrance', () => {
  it('DOM10: installs a web server where none is', async () => {
    const { s } = await open({}, 'none');
    end = startFeeds();
    expect(await screen.findByText('Nothing receives visitors yet')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click(/^nginx/, 'radio');
    await click('Install nginx');
    await confirm('Install nginx', 'Web server');
    await waitFor(() => expect(lastOf(s, 'domains.entrance.install')).toEqual({ kind: 'nginx' }));
    expect(await screen.findByText('No address yet.')).toBeTruthy();
    expect(screen.getByText('Connect a domain to one of your applications.')).toBeTruthy();
  });
  it('DOM10: beside a present web server it says what changes before it may add files', async () => {
    const { s } = await open({}, 'watch');
    await click(/^Add own files/, 'radio');
    expect(screen.getByText(/^One new file beside \/etc\/nginx\/nginx.conf/)).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Let NOVA add files');
    await confirm('Let NOVA add files', 'Web server');
    await waitFor(() => expect(lastOf(s, 'domains.entrance.role')).toEqual({ kind: 'nginx', role: 'add' }));
  });
  it('DOM10: explains a container that holds the ports, and offers nothing to install', async () => {
    await open({}, 'none', over(() => ({ entrance: { name: '', version: '', role: 'watch', running: false, installed: false, can: [], elsewhere: { what: 'traefik', where: 'proxy-1' } }, holders: [{ port: 443, address: '0.0.0.0', program: 'traefik', container: 'proxy-1' }] })));
    expect(await screen.findByText('Traefik already receives the visitors.')).toBeTruthy();
    expect(screen.getByText(/It runs in the container proxy-1/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Install/ })).toBeNull();
    expect(await problems()).toEqual([]);
  });
  it('DOM10: says that the web server stands still', async () => {
    await open({}, 'ready', over((o) => ({ entrance: { ...o.entrance, running: false } })));
    expect(await screen.findByText('nginx does not run, so nobody reaches your addresses.')).toBeTruthy();
  });
});

describe('found', () => {
  it('INS13: marks a website that somebody adopted', async () => {
    await open({ tab: 'found' }, 'ready', over((o) => { const x = o.servers[0]!.sites[0]!; return { adopted: [{ kind: o.servers[0]!.kind, file: x.file, line: x.line, project: 'shop', projectName: 'shop-api' }] }; }));
    expect(await screen.findByText('Adopted with shop-api')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM-10-E1: names the line of a rule that is too special and opens the file there', async () => {
    const go = vi.fn(() => ({ id: 'w', closed: Promise.resolve() }));
    setDesktop({ open: go, apps: () => [{ id: 'editor' }] } as never);
    await open({ tab: 'found' });
    expect(await screen.findByText('One rule is too special to be shown here.')).toBeTruthy();
    expect(screen.getByText('/etc/nginx/sites-enabled/legacy.example, line 23')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Take over legacy.example' })).toBeNull();
    expect(await problems()).toEqual([]);
    await click('Open in editor: /etc/nginx/sites-enabled/legacy.example, line 23');
    expect(go).toHaveBeenCalledWith('editor', { path: '/etc/nginx/sites-enabled/legacy.example', line: 23 }, undefined);
  });
  it('DOM10: only shows the addresses of Traefik and of web servers in containers', async () => {
    const site = { file: 'container shop-1', line: 0, names: ['app.example'], ports: [443], targets: ['shop-1:3000'], special: { file: 'container shop-1', line: 0, text: 'traefik.http.routers.app.rule=Host(`app.example`)' } };
    await open({ tab: 'found' }, 'ready', over((o) => ({ servers: [{ ...o.servers[0]!, kind: 'traefik', version: '3.2', role: 'watch', config: 'container proxy-1', sites: [site] }] })));
    expect(await screen.findByText('NOVA only shows this address.')).toBeTruthy();
    expect(screen.getByText('app.example')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Take over|Open|Let NOVA/ })).toBeNull();
    expect(await problems()).toEqual([]);
  });
  it('DOM-10-E2: shows the error in the present settings with its place, and adds nothing', async () => {
    await open({ tab: 'found' }, 'watch', over((o) => ({ servers: o.servers.map((x) => ({ ...x, broken: { file: '/etc/nginx/nginx.conf', line: 7, text: 'unknown directive "servr"' } })) })));
    expect(await screen.findByText('The present settings of nginx contain an error, so nothing can be added safely.')).toBeTruthy();
    expect(screen.getByText('/etc/nginx/nginx.conf, line 7')).toBeTruthy();
    const b = screen.getByRole('button', { name: 'Let NOVA add files' });
    expect(b.getAttribute('aria-disabled') ?? String((b as HTMLButtonElement).disabled)).toBe('true');
  });
  it('DOM10: warns of folders through which the keys of a present Caddy can be reached, before it is joined', async () => {
    const open_ = over((o) => ({ servers: o.servers.map((x) => ({ ...x, kind: 'caddy', open: [{ folder: '/srv/shared', where: '/srv/shared', why: 'writable' }] })) }));
    await open({}, 'watch', open_);
    expect(await screen.findByText('Private keys can be reached through these folders')).toBeTruthy();
    expect(screen.getByText('/srv/shared')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DOM10: offers no change for a web server in a container', async () => {
    await open({ tab: 'found' }, 'ready', over((o) => ({ servers: [{ ...o.servers[0]!, role: 'watch', config: 'container web-1', sites: [] }] })));
    expect(await screen.findByText(/^It runs in the container web-1/)).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Let NOVA add files' })).toBeNull();
  });
  it('DOM10: compares before and after, and takes over all names of a file', async () => {
    const { s } = await open({ tab: 'found' });
    end = startFeeds();
    await click('Take over intranet.example');
    const before = await screen.findByRole('region', { name: 'Before' });
    expect(lastOf(s, 'domains.entrance.compare')).toEqual({ kind: 'nginx', file: '/etc/nginx/sites-enabled/intranet.example' });
    expect(within(before).getByText('127.0.0.1:8090')).toBeTruthy();
    expect(within(screen.getByRole('region', { name: 'After' })).getByText('/: Port 8090')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Take over');
    await confirm('Take over', 'intranet.example');
    const input = { kind: 'nginx', file: '/etc/nginx/sites-enabled/intranet.example', names: ['intranet.example', 'wiki.example'] };
    await waitFor(() => expect(lastOf(s, 'domains.entrance.adopt')).toEqual(input));
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Before' })).toBeNull());
  });
  it('DOM10: gives an address back', async () => {
    const { s, r } = await open({ address: 'blog' });
    end = startFeeds();
    expect(screen.queryByRole('button', { name: 'Disconnect address' })).toBeNull();
    await click('Give back');
    await confirm('Give back', 'blog.example');
    await waitFor(() => expect(lastOf(s, 'domains.entrance.return')).toEqual({ address: 'blog', name: 'blog.example' }));
    await waitFor(() => expect(r.params()['address']).toBeUndefined());
  });
  it('DOM10: reads anew and shows faults with the next step', async () => {
    const { s } = await open({ tab: 'found' }, 'ready', fails('domains.find', 'UNAVAILABLE', 'The helper does not answer.', { next: 'Try again in a moment.' }));
    await click('Look again');
    await waitFor(() => expect(sent(s, 'domains.find')).toHaveLength(1));
    expect(await screen.findByText(/The helper does not answer/)).toBeTruthy();
  });
});
