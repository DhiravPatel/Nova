import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createRef } from 'react';
import { readdirSync, readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { beforeEach, expect, it } from 'vitest';
import { registerTexts } from '@/i18n';
import { explained, help, howMuch, loadHelp, openedMore, showOnce } from '@/sdk/help.ts';
import { notifyFault } from '@/sdk/action.ts';
import { NovaFault } from '@/sdk/fault.ts';
import { wish } from '@/sdk/wish.ts';
import { mock, notices, problems, renderIn, setDesktop } from '@/testing';
import { CommandBehind, Disclosure, Table } from '@/ui';
import helpMock from '../apps/help/mock.ts';
import filesTexts from '../apps/files/en.json';
import { explain, ExplainLayer, ViewLine } from './Explain.tsx';
import { loadExplanation, type Explanation } from './explain.ts';
import { NewsCard } from './News.tsx';

const user = userEvent.setup();
const opened: [string, unknown][] = [];
beforeEach(() => {
  opened.length = 0;
  localStorage.clear();
  setDesktop({ open: (id, p) => { opened.push([id, p]); return true; }, app: () => undefined, apps: () => [], pin() {} });
});
const start = async (...more: Parameters<typeof mock>) => {
  const s = await mock(helpMock, ...more);
  await act(loadHelp);
  return s;
};

it('HLP-02: every window explains at most seven parts that exist in its texts', () => {
  const apps = join(import.meta.dirname, '../apps');
  const wrong: string[] = [];
  for (const id of readdirSync(apps).filter((d) => existsSync(join(apps, d, 'index.ts')))) {
    const e = JSON.parse(readFileSync(join(apps, id, 'help.json'), 'utf8')) as Explanation;
    const source = readdirSync(join(apps, id), { recursive: true }).map(String).filter((f) => f.endsWith('.tsx') && !f.includes('.test.')).map((f) => readFileSync(join(apps, id, f), 'utf8')).join('\n');
    const t = JSON.parse(readFileSync(join(apps, id, 'en.json'), 'utf8')) as Record<string, unknown>;
    if (!e.parts.length || e.parts.length > 7 || new Set(e.parts.map((p) => p.at)).size !== e.parts.length) wrong.push(`${id}: number of parts`);
    for (const p of e.parts) {
      const v = p.at.split('.').reduce<unknown>((x, k) => (x as Record<string, unknown> | undefined)?.[k], t);
      if (typeof v !== 'string' || v.includes('{')) wrong.push(`${id}: ${p.at} is no text`);
      // Used as it is, or as `tab.${id}`.
      if (!source.includes(`'${p.at}'`) && !source.includes(`\`${p.at.slice(0, p.at.lastIndexOf('.') + 1)}\${`)) wrong.push(`${id}: ${p.at} is never shown`);
    }
  }
  expect(wrong).toEqual([]);
});

it('HLP-02: marks are listed in order, and the next click elsewhere takes them away', async () => {
  await start();
  registerTexts('files', 'FIL', filesTexts, () => Promise.resolve(filesTexts));
  await loadExplanation('files');
  const body = createRef<HTMLDivElement>();
  const r = render(<div ref={body}><button type="button">{filesTexts.tab.trash}</button><ExplainLayer id="w1" app="files" body={body} /></div>);
  act(() => explain({ id: 'w1', app: 'files' }));
  const box = await screen.findByRole('dialog', { name: 'What is what in Files' });
  expect(document.activeElement).toBe(box);
  expect(box.querySelector('ol')!.children).toHaveLength(7);
  expect(await problems(r.container)).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Trash' }));
  expect(explained.get()).toBeNull();
  act(() => explain({ id: 'w1', app: 'files' }));
  await user.keyboard('{Escape}');
  expect(explained.get()).toBeNull();
});

it('HLP-02-E1: a window without an explanation leads to the search', async () => {
  await start();
  await loadExplanation('nobody');
  act(() => explain({ id: 'w2', app: 'nobody' }));
  expect(notices.get().at(-1)!.text).toBe('This window is not explained yet.');
  expect(opened).toEqual([['help', expect.objectContaining({ search: '', from: 'nobody' })]]);
});

it('HLP-07: the view stands at the bottom, changes for one window and can be undone', async () => {
  await start();
  renderIn(<ViewLine app="test" round={false} />);
  await user.click(screen.getByRole('button', { name: 'View: Normal' }));
  await user.click(await screen.findByRole('menuitemcheckbox', { name: 'Calm' }));
  expect(await screen.findByRole('button', { name: 'View: Calm' })).toBeTruthy();
  expect(howMuch(help.get(), 'files')).toBe('normal');
  await user.click(screen.getByRole('button', { name: 'Undo' }));
  expect(await screen.findByRole('button', { name: 'View: Normal' })).toBeTruthy();
  expect(help.get()!.windows).toEqual({});
});

it('HLP-07: calm leaves out rare columns with a way to them, and never a warning', async () => {
  await start();
  act(() => help.set({ ...help.get()!, windows: { test: 'calm' } }));
  const v = (r: { n: string }) => r.n;
  const columns = [{ id: 'name', header: 'Name', value: v }, { id: 'size', header: 'Size', value: v }, { id: 'owner', header: 'Owner', value: v, hideBelow: 640 }, { id: 'problems', header: 'Problems', value: v, hideBelow: 650 }, { id: 'sum', header: 'Sum', value: v, hideBelow: 650, always: true }];
  renderIn(<Table label="Things" rows={[{ n: 'a' }]} rowKey={(r) => r.n} columns={columns} />);
  const heads = () => screen.getAllByRole('columnheader').map((h) => h.textContent);
  expect(heads()).toEqual(['Name', 'Size', 'Problems', 'Sum']);
  await user.click(screen.getByRole('button', { name: 'Show 1 more column' }));
  expect(heads()).toContain('Owner');
});

it('HLP-07: whoever opens “more” three times at one place is offered the complete view once', async () => {
  await start();
  renderIn(<Disclosure title="Details of a secret name"><p>inside</p></Disclosure>);
  const b = screen.getByRole('button', { name: 'Details of a secret name' });
  for (let i = 0; i < 4; i++) await user.click(b);
  expect(notices.get()).toEqual([]);
  await user.click(b);
  expect(notices.get().at(-1)!.text).toBe('You often open details here.');
  expect(JSON.stringify(localStorage)).not.toContain('secret name');
  await user.click(screen.getByRole('button', { name: 'Show everything in this window' }));
  await waitFor(() => expect(howMuch(help.get(), 'test')).toBe('complete'));
  act(() => { for (let i = 0; i < 5; i++) openedMore('test', 'x'); });
  expect(notices.get().filter((n) => n.key === 'more')).toEqual([]);
});

it('HLP-07-E1: something hidden is shown for this once, and nothing is stored', async () => {
  const s = await start();
  act(() => help.set({ ...help.get()!, view: 'calm' }));
  act(() => showOnce('logs'));
  expect(howMuch(help.get(), 'logs')).toBe('complete');
  expect(howMuch(help.get(), 'files')).toBe('calm');
  expect(s.log.some((c) => c.action === 'hlp.view.set')).toBe(false);
});

it('HLP-01: a question shows the command behind it on request, and always in learning mode', async () => {
  const s = await start(({ handle }) => handle('services.restart', (_, c) => { c.confirm('Disrupt', 'nginx'); return {}; }));
  renderIn(<p>desk</p>);
  const go = wish('services.restart', { service: 'nginx' }).catch(() => 'no');
  await user.click(await screen.findByRole('button', { name: 'Show the command' }));
  expect(await screen.findByText('sudo systemctl restart nginx')).toBeTruthy();
  expect(screen.getByText('with the rights of root')).toBeTruthy();
  expect(screen.getByText(/tests the settings of known services/)).toBeTruthy();
  // Typing it instead means that the click does not happen.
  await user.click(screen.getByRole('button', { name: 'Open in the terminal' }));
  expect(await go).toBe('no');
  await waitFor(() => expect(opened[0]![0]).toBe('terminal'));
  expect(JSON.stringify(opened)).not.toContain('systemctl');
  expect(s.log.filter((c) => c.action === 'services.restart' && c.confirm)).toEqual([]);

  act(() => help.set({ ...help.get()!, learning: true }));
  renderIn(<><CommandBehind action="services.restart" input={{ service: 'redis' }} /><CommandBehind action="files.list" /></>);
  expect(await screen.findByText('sudo systemctl restart redis')).toBeTruthy();
  expect(screen.getAllByRole('button', { name: 'Hide the command' })).toHaveLength(1);
});

it('HLP-06: an error message leads to its explanation', async () => {
  await start();
  renderIn(<p>desk</p>);
  act(() => notifyFault(new NovaFault({ code: 'FIL-08-E1', message: 'The disk is full.', status: 507 })));
  await user.click(screen.getByRole('button', { name: 'Details for FIL-08-E1' }));
  await user.click(screen.getByRole('button', { name: 'Look it up' }));
  expect(opened).toEqual([['help', expect.objectContaining({ error: 'FIL-08-E1' })]]);
});

const point = { version: '0.1.0', kind: 'removed', module: 'FIL', text: 'The old list is gone.', instead: 'Use the new list.' };
it('HLP-09: news wait while something critical is open, and are marked as seen on closing', async () => {
  let severity = 'critical';
  const s = await start(({ handle }) => {
    handle('alerts.overview', () => ({ open: [{ id: 'a', title: 'x', severity }] }));
    handle('hlp.news', () => ({ version: '0.1.0', points: [point], all: [point], says: 'Six versions have passed since your last visit.', next: 'The most important points of all are combined.' }));
  });
  renderIn(<NewsCard />);
  await act(() => new Promise((r) => setTimeout(r, 50)));
  expect(screen.queryByText('New in NOVA 0.1.0')).toBeNull();
  severity = 'warning';
  act(() => s.emit('alert.resolved', { kind: 'alert', id: 'a', name: 'x' }));
  const card = await screen.findByRole('region', { name: 'New in NOVA 0.1.0' });
  expect(card.textContent!.indexOf('Use the new list.')).toBeLessThan(card.textContent!.indexOf('The old list is gone.'));
  expect(await problems(card)).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Got it' }));
  expect(screen.queryByText('New in NOVA 0.1.0')).toBeNull();
  await waitFor(() => expect(s.log.some((c) => c.action === 'hlp.news.seen')).toBe(true));
});

it('without help on this server nothing of it is offered', async () => {
  await mock();
  await act(loadHelp);
  renderIn(<><ViewLine app="files" round={false} /><CommandBehind action="services.restart" /><NewsCard /></>);
  expect(screen.queryByRole('button')).toBeNull();
});
