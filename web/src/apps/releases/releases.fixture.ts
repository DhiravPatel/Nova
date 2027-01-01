import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { fault, type MockApi } from '@/mock';
import { mock, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import { releases } from './mock.ts';

export const user = userEvent.setup();
export type Server = Awaited<ReturnType<typeof mock>>;
export const sent = (s: Server, action: string) => s.log.filter((l) => l.action === action);
export const lastOf = (s: Server, action: string) => sent(s, action).at(-1)?.input;
const projects = (api: MockApi) => api.handle('projects.list', () => ({ projects: [{ id: 'website1', name: 'website', trusted: true, mine: true }, { id: 'theme111', name: 'theme', trusted: false, mine: true }, { id: 'other', name: 'not mine', trusted: true, mine: false }] }));
export const open = async (params = {}, how: Parameters<typeof releases>[0] = 'ready', ...more: ((api: MockApi) => void)[]) => {
  const s = await mock(projects, releases(how, { pace: 4 }), ...more);
  return { s, r: await renderApp(app, { texts, params }) };
};
export const fails = (action: string, ...f: Parameters<typeof fault>) => (api: MockApi) => api.handle(action, () => { throw fault(...f); });
export const click = async (name: string | RegExp, role = 'button') => user.click(await screen.findByRole(role, { name }));
/** Says yes; a name is typed where the server wants that, and then the identity is shown. */
export async function confirm(verb: string, name?: string, identity = false) {
  const q = await screen.findByRole('alertdialog');
  if (name) await user.type(within(q).getByRole('textbox'), name);
  await user.click(within(q).getByRole('button', { name: verb }));
  if (identity) await user.type(await screen.findByLabelText(/code/i, { selector: 'input' }), '123456{Enter}');
}
export const type = async (label: RegExp | string, text: string) => { const e = await screen.findByLabelText(label, { selector: 'input,textarea' }); await user.clear(e); await user.click(e); if (text) await user.paste(text); };
/** Changes the usual answer of an action, for states that the mock does not have. */
export const changed = <T,>(action: string, f: (usual: T) => T) => (api: MockApi) => {
  const handlers = (api as unknown as { handlers: Map<string, (i: unknown, c: unknown) => unknown> }).handlers;
  const usual = handlers.get(action)!;
  api.handle(action, async (i, c) => f((await usual(i, c)) as T));
};
