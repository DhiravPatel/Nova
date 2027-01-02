import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { mock, notices, onlyPermissions, problems, renderApp, setDesktop } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import helpMock from './mock.ts';
import { between } from './Picture.tsx';

const user = userEvent.setup();
const opened: [string, unknown][] = [];
const open = (params = {}) => {
  opened.length = 0;
  setDesktop({
    open: (id, p) => { opened.push([id, p]); return true; }, app: () => undefined, pin() {}, keys: (c) => (c === 'help' ? 'alt+h' : ''),
    apps: () => [app, { ...app, id: 'files', module: 'FIL', commands: [{ id: 'trash', title: 'x', params: { tab: 'trash' } }] }, { ...app, id: 'disks', module: 'STO', commands: [] }],
  });
  return renderApp(app, { texts, params });
};

it('HLP-05: a question with a certain answer is answered above the list, and leads to the place', async () => {
  await mock(helpMock);
  const r = await open({ from: 'files' });
  expect(await screen.findByText(/only in English/)).toBeTruthy();
  await user.type(screen.getByLabelText('What do you want to know?'), 'deleted');
  const answer = await screen.findByRole('region', { name: 'Answer' });
  await user.click(within(answer).getByRole('button', { name: 'the trash' }));
  expect(opened).toEqual([['files', { tab: 'trash' }]]);
  expect(screen.getByText('rm notes.txt')).toBeTruthy();
  expect(await problems(r.container)).toEqual([]);
  await user.click(within(screen.getByRole('list', { name: 'Results' })).getByRole('button', { name: 'Files' }));
  expect(await screen.findByRole('heading', { name: 'How do I get back a deleted file?' })).toBeTruthy();
});

it('HLP-05-E1: nothing found offers close words and a report of the gap, which is sent nowhere', async () => {
  const s = await mock(helpMock);
  await open({ search: 'wildcart' });
  expect(await screen.findByText('Nothing found for "wildcart".')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'wildcard' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Report this gap' }));
  expect(await screen.findByDisplayValue('I looked for “wildcart” in the help.')).toBeTruthy();
  expect(s.log.some((c) => c.action.startsWith('hlp.report'))).toBe(false);
});

it('HLP-06: explains cause, effect and solution in this order, and says what helped last time', async () => {
  await mock(helpMock);
  const r = await open({ error: 'FIL-08-E1', from: 'files' });
  expect(await screen.findByRole('heading', { name: 'The disk is full.' })).toBeTruthy();
  const order = screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent);
  expect(order).toEqual(['Cause', 'Effect', 'Solution']);
  expect(screen.getByText('Clean up the disk')).toBeTruthy();
  // The message does not stay in the address, because it can hold a name.
  expect(JSON.stringify(r.params())).not.toContain('FIL-08-E1');
  await user.click(screen.getByRole('button', { name: 'Open the place to solve it' }));
  expect(opened[0]![0]).toBe('disks');
  expect(await problems(r.container)).toEqual([]);
});

it('HLP-06-E1: an unknown message is explained in parts and can be reported', async () => {
  await mock(helpMock);
  await open({ tab: 'error' });
  await user.type(screen.getByLabelText(/^Number or message/), 'strange EPERM');
  await user.click(screen.getByRole('button', { name: 'Look up' }));
  expect(await screen.findByText('This message is not known yet.')).toBeTruthy();
  expect(screen.getByText('the system did not allow it')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Report it' })).toBeTruthy();
});

it('HLP-08: the whole report is shown first, and stored as a file while there is no place for it', async () => {
  const s = await mock(helpMock, ({ handle }) => handle('upd.facts.list', () => [{ name: 'facts-1.txt', at: '2026-01-01T00:00:00Z', size: 900 }]));
  const saved = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:x');
  const went = vi.spyOn(window, 'open').mockReturnValue(null);
  const r = await open({ tab: 'report' });
  expect(screen.getByRole('button', { name: 'Read the report' }).getAttribute('aria-disabled')).toBe('true');
  await user.type(screen.getByLabelText(/^What did you do/), 'Opened the folder of Robin');
  await user.type(screen.getByLabelText(/^What happened/), 'It stayed empty');
  await user.click(screen.getByRole('button', { name: 'Read the report' }));
  const look = await screen.findByRole('region', { name: 'The whole report' });
  expect(look.textContent).toContain('[person 1]');
  expect(look.textContent).not.toContain('Robin');
  expect(screen.getByText('1 place was replaced by a mark.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Attach' }));
  await waitFor(() => expect(screen.getByRole('region', { name: 'The whole report' }).textContent).toContain('All parts answer.'));
  await user.click(screen.getByRole('button', { name: 'Store as a file' }));
  expect(saved).toHaveBeenCalledOnce();
  expect(await (saved.mock.calls[0]![0] as Blob).text()).toBe(screen.getByRole('region', { name: 'The whole report' }).textContent);
  expect(await screen.findByText('The report was stored as a file.')).toBeTruthy();
  expect(went).not.toHaveBeenCalled();
  expect(s.log.filter((c) => c.action === 'hlp.report.attach')).toHaveLength(1);
  expect(await problems(r.container)).toEqual([]);
});

it('HLP-08: a hole is recognised and never offered in public', async () => {
  await mock(helpMock, ({ handle }) => handle('hlp.report.prepare', () => ({ title: 'x', text: 'x', hole: true, because: 'without password', place: { issues: 'https://code.example/nova/issues', mail: 'security@nova.example', key: 'AB12' }, open: 'https://code.example/new', hidden: 0 })));
  await open({ tab: 'report' });
  await user.type(screen.getByLabelText(/^What happened/), 'I came in without password');
  await user.click(screen.getByRole('button', { name: 'Read the report' }));
  expect(await screen.findByText('This does not belong in public')).toBeTruthy();
  expect(screen.getByText('security@nova.example')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Open it at the project' })).toBeNull();
});

it('HLP-08: somebody without the right sees no facts, and nobody asks for them', async () => {
  const s = await mock(helpMock);
  onlyPermissions(s, []);
  await open({ tab: 'report' });
  await user.type(screen.getByLabelText(/^What happened/), 'x');
  await user.click(screen.getByRole('button', { name: 'Read the report' }));
  await screen.findByRole('region', { name: 'The whole report' });
  expect(screen.queryByText(/No facts for support/)).toBeNull();
  expect(s.log.some((c) => c.action === 'upd.facts.list')).toBe(false);
});

it('HLP-08: a cover stays inside of the picture, whichever way it was drawn', () => {
  expect(between({ x: 50, y: 40 }, { x: -9, y: 300 }, { w: 100, h: 200 })).toEqual({ x: 0, y: 40, w: 50, h: 160 });
});

it('HLP-09: everything new can be read again, version by version', async () => {
  await mock(helpMock);
  await open({ tab: 'news' });
  expect(await screen.findByRole('heading', { name: 'Version 0.0.9' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Show it' }));
  expect(opened).toEqual([['files', { tab: 'trash' }]]);
});

it('articles say which shortcut is set now, and links that somebody may not follow stay text', async () => {
  await mock(helpMock);
  const r = await open({ article: 'keyboard' });
  expect(await screen.findByText(/explains the open window/)).toBeTruthy();
  expect(r.container.querySelector('kbd')).toBeTruthy();
  expect(notices.get()).toEqual([]);
});
