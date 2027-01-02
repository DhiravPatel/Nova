import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { wish } from '@/sdk';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from '../en.json';
import app from '../index.ts';
import containers from '../mock.ts';
import { compare, near } from './compare.ts';
import { invent, swap } from './Edit.tsx';

// The real editor needs a layout, which the test page does not have.
vi.mock('./FileEditor.tsx', () => ({ default: ({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) => <textarea aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} /> }));

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(containers, ({ handle }) => handle('projects.list', () => ({ projects: [{ id: 'p1', name: 'Shop' }] })));
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  startFeeds();
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params: { section: 'stacks', ...params } }), { server: s });
}
const write = async (text: string) => { const e = await screen.findByLabelText('Text of compose.yaml'); await user.clear(e); await user.click(e); await user.paste(text); };

it('CTR21 T01: shows stacks of NOVA and of others, and what runs', async () => {
  await start();
  expect(await screen.findByText('shop')).toBeTruthy();
  expect(screen.getByText('2 of 2 running')).toBeTruthy();
  expect(screen.getByText('Started elsewhere')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('CTR21 T02: a new stack is checked, asks for its values, and starts', async () => {
  const r = await start({ page: 'new' });
  await user.type(await screen.findByLabelText(/^Name of the stack/), 'blog');
  await write('services:\n  web:\n    imge: nginx\n');
  expect(await screen.findByText('“imge” is not known here.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use “image”' }));
  await waitFor(() => expect(screen.queryByText('“imge” is not known here.')).toBeNull());
  await write('services:\n  db:\n    image: postgres:17\n    environment:\n      P: ${DB_PASSWORD}\n');
  await user.click(await screen.findByRole('button', { name: 'Make a strong value for DB_PASSWORD' }));
  expect(await screen.findByText('Will be created')).toBeTruthy();
  expect(screen.getByText('New network: blog_default')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Start the stack' }));
  await user.click(await screen.findByRole('button', { name: 'Start blog' }));
  await waitFor(() => expect(r.params()).toMatchObject({ stack: 'docker/blog' }));
  const sent = r.server.log.findLast((l) => l.action === 'stacks.apply')!.input as { secrets: Record<string, string>; values: object; base: number };
  expect(sent.secrets.DB_PASSWORD).toMatch(/^[a-zA-Z0-9]{32}$/);
  expect(sent).toMatchObject({ values: {}, base: 0 });
  expect(JSON.stringify(r.params())).not.toContain(sent.secrets.DB_PASSWORD);
});

it('CTR21 T03: a part that fails is named, with the way to its log', async () => {
  const r = await start({ page: 'new' });
  await user.type(await screen.findByLabelText(/^Name of the stack/), 'blog');
  await write('services:\n  web:\n    image: broken\n  db:\n    image: postgres\n');
  await screen.findAllByText('Will be created');
  await user.click(screen.getByRole('button', { name: 'Start the stack' }));
  await user.click(await screen.findByRole('button', { name: 'Start blog' }));
  expect(await screen.findByText('1 of 2 parts are running. “web” stopped with an error.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open the log of web' }));
  await waitFor(() => expect(r.params()).toMatchObject({ tab: 'logs', from: 'start' }));
});

it('CTR22 T01: only the changed part is listed as new, and a faster person is shown', async () => {
  const r = await start({ stack: 'docker/shop', page: 'file' });
  await write('services:\n  web:\n    image: ghcr.io/example/shop-web:2.6\n  db:\n    image: postgres:17\n');
  expect(await screen.findByText('New image')).toBeTruthy();
  expect(screen.getByText('Stays as it is')).toBeTruthy();
  await wish('test.stack', { version: 3 });
  await user.click(screen.getByRole('button', { name: 'Carry out the changes' }));
  expect(await screen.findByText('Sam Example changed this stack 2 minutes ago.')).toBeTruthy();
  expect(await screen.findByText(/shop-web:2\.5/, { selector: 'div' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use my text on top of it' }));
  await user.click(await screen.findByRole('button', { name: 'Carry out the changes' }));
  await user.click(await screen.findByRole('button', { name: 'Update shop' }));
  await waitFor(() => expect(r.server.log.findLast((l) => l.action === 'stacks.apply')).toMatchObject({ input: { base: 3 }, confirm: { object: 'shop' } }));
});

it('CTR22 T01: news of somebody else never take away the text that is being written', async () => {
  await start({ stack: 'docker/shop', page: 'file' });
  const mine = 'services:\n  web:\n    image: mine:1\n';
  await write(mine);
  await wish('test.stack', { version: 3, event: true });
  expect(await screen.findByText('Sam Example changed this stack meanwhile.')).toBeTruthy();
  expect((screen.getByLabelText('Text of compose.yaml') as HTMLTextAreaElement).value).toBe(mine);
});

it('CTR22 T04: takes the file of the project, writes it back and suggests the commit', async () => {
  const r = await start({ page: 'new' });
  await user.type(await screen.findByLabelText(/^Name of the stack/), 'blog');
  await user.click(await screen.findByRole('combobox', { name: /^Project/ }));
  await user.click(await screen.findByRole('option', { name: 'Shop' }));
  expect(await screen.findByText('Also there: compose.prod.yaml')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Use deploy/compose.yaml' }));
  expect((screen.getByLabelText('Text of compose.yaml') as HTMLTextAreaElement).value).toContain('shop-web:2.9');
  await user.click(screen.getByRole('checkbox', { name: 'Also write this text into the project' }));
  await user.type(await screen.findByLabelText(/^DB_PASSWORD/), 'x');
  await screen.findAllByText('Will be created');
  await user.click(screen.getByRole('button', { name: 'Start the stack' }));
  await user.click(await screen.findByRole('button', { name: 'Start blog' }));
  expect(await screen.findByText('The file of the project was changed: deploy/compose.yaml')).toBeTruthy();
  expect(r.server.log.findLast((l) => l.action === 'stacks.apply')).toMatchObject({ input: { project: 'p1', folder: 'deploy', write: true } });
});

it('CTR22 T02: a change by hand has to be decided', async () => {
  await start({ stack: 'docker/shop' });
  await screen.findByText('web');
  await wish('test.stack', { byHand: true });
  await user.click(screen.getByRole('tab', { name: 'File' }));
  expect(await screen.findByText('Changed by hand, beside NOVA: db')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Carry out the changes' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(screen.getByRole('checkbox', { name: 'Undo these changes, the file is right' }));
  await waitFor(() => expect(screen.getByRole('button', { name: 'Carry out the changes' }).getAttribute('aria-disabled')).not.toBe('true'));
});

it('CTR22 T03: an earlier version is compared and put back', async () => {
  const r = await start({ stack: 'docker/shop', page: 'versions' });
  await user.click(await screen.findByRole('button', { name: 'Compare version 1 with the one of now' }));
  expect(await screen.findByText(/shop-web:2\.3/, { selector: 'div' })).toBeTruthy();
  const go = screen.getByRole('button', { name: 'Go back to version 1' });
  await waitFor(() => expect(go.getAttribute('aria-disabled')).not.toBe('true'));
  await user.click(go);
  const d = await screen.findByRole('alertdialog');
  await user.click(within(d).getByRole('button', { name: 'Go back to version 1' }));
  await waitFor(() => expect(r.server.log.findLast((l) => l.action === 'stacks.apply')).toMatchObject({ input: { from: 1, base: 2 }, confirm: { object: 'shop' } }));
});

it('CTR21: a stack from a terminal is taken over only when asked', async () => {
  await start({ stack: 'docker/mail', page: 'new' });
  await write('services:\n  mailer:\n    image: mailer:3\n');
  expect(await screen.findByText('Another program started this stack.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Start the stack' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(screen.getByRole('checkbox', { name: 'NOVA may take this stack over' }));
  await waitFor(() => expect(screen.getByRole('button', { name: 'Start the stack' }).getAttribute('aria-disabled')).not.toBe('true'));
});

it('CTR21: removing keeps the volumes and names them', async () => {
  await start();
  await user.click(await screen.findByRole('button', { name: 'Actions for shop' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Remove the stack' }));
  await user.type(await screen.findByLabelText(/Type shop to confirm/), 'shop');
  await user.click(screen.getByRole('button', { name: 'Remove shop' }));
  expect(await screen.findByText('This volume stays: shop_data')).toBeTruthy();
});

it('CTR21: who may only look sees names, not files', async () => {
  await start({ stack: 'docker/shop' }, ['containers.read']);
  expect(await screen.findByText('You see only the names of the parts.')).toBeTruthy();
});

it('compares files line by line', () => {
  expect(compare('a\nb\nc', 'a\nx\nc').map((l) => l.kind + l.text)).toEqual(['samea', 'goneb', 'newx', 'samec']);
  expect(compare('', 'a')).toEqual([{ kind: 'gone', text: '' }, { kind: 'new', text: 'a' }]);
  const long = Array.from({ length: 50 }, (_, i) => String(i));
  const l = near(compare(long.join('\n'), long.with(25, 'x').join('\n')));
  expect(l).toHaveLength(10);
  expect(l[0]).toBeNull();
  expect(swap('a:\n  imge: $& x', { file: '', line: 2, code: '', message: '', word: 'imge', suggest: '$&' })).toBe('a:\n  $&: $& x');
  expect(invent()).not.toBe(invent());
});
