/* What the tests of this application share. It is not part of the application. */
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect } from 'vitest';
import type { Params } from '@/sdk';
import { mock, renderApp } from '@/testing';
import type { MockServer } from '@/mock';
import texts from './en.json';
import app from './index.ts';
import databases from './mock.ts';

export const user = userEvent.setup();
export const show = (params: Params = {}, phone = false) => renderApp(app, { texts, params, handle: phone ? { phone: true } : {} });
export const orders = { db: 'shop', tab: 'tables', schema: 'public', table: 'orders' };
/** Queries are streams, which the mock does not note down by itself. */
export const follow = (s: MockServer) => ['databases.query', 'databases.saved.run'].forEach((action) => {
  const fn = s.streamFor(action)!;
  s.stream(action, (input, x) => { s.log.push({ action, input, via: 'live' }); return fn(input, x); });
});
export const start = async (params: Params = {}, part = databases) => { const s = await mock(part); follow(s); const w = await show(params); return { s, w }; };
export const sent = (s: MockServer, action: string) => s.log.filter((l) => l.action === action).map((l) => l.input as Record<string, unknown>);
export const press = async (name: string | RegExp, inside?: HTMLElement) => user.click(await (inside ? within(inside) : screen).findByRole('button', { name }));
export const choose = async (label: string | RegExp, option: string | RegExp, inside?: HTMLElement) => {
  await user.click(await (inside ? within(inside) : screen).findByRole('combobox', { name: label }));
  await user.click(await screen.findByRole('option', { name: option }));
};
export const act = async (name: string, item: string | RegExp) => {
  await press(`Actions for ${name}`);
  await user.click(await screen.findByRole('menuitem', { name: item }));
};
/** A question and the code of a second step repeat an action, so it may have been sent more often. */
export const until = (s: MockServer, action: string, n = 1) => waitFor(() => expect(sent(s, action).length).toBeGreaterThanOrEqual(n));
/** Types the name into the question and gives the code of a second step. */
export async function confirm(verb: string, name?: string, identity = !!name) {
  const q = await screen.findByRole('alertdialog');
  if (name) await user.type(within(q).getByRole('textbox'), name);
  await user.click(within(q).getByRole('button', { name: verb }));
  if (identity) await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
}
