import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderIn } from '@/testing';
import { useAction } from '@/sdk';
import { Button } from '@/ui';
import { desk, emptyDesk } from './desk.ts';
import { PeopleButton, SharingBanner } from './Here.tsx';
import { shares, startHere, type SharedShell } from './here.ts';
import { registerApp } from './registry.ts';
import type { Win } from './desk.ts';
import projects from '../apps/projects/index.ts';

const user = userEvent.setup();
const website = { kind: 'project', id: 'website1', name: 'website' };
const kim = { person: 'kim', name: 'Kim Example', state: 'present', open: [website], changing: [] };
const win = (id: string, project: string, min: boolean): Win => ({ id, app: 'projects', params: { project }, title: '', rect: { x: 0, y: 0, w: 1, h: 1, aw: 1, ah: 1 }, mode: 'free', min });

it('COL-01: tells what is open, without what is minimised, and shows who else is here', async () => {
  const s = await mock((api) => api.stream('presence.watch', (_, c) => c.send({ off: false, mine: 'present', people: [kim] })));
  registerApp(projects);
  desk.set({ ...emptyDesk, windows: [win('a', 'website1', false), win('b', 'secret11', true)] });
  const stop = startHere();
  renderIn(<PeopleButton className="" />);
  await user.click(await screen.findByRole('button', { name: 'Who is here: 1 more person' }));
  expect(await screen.findByText('Kim Example')).toBeTruthy();
  expect(screen.getByText('website')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await waitFor(() => expect(s.log.find((l) => l.action === 'presence.open')?.input).toMatchObject({ open: [{ kind: 'project', id: 'website1' }] }), { timeout: 3000 });
  await user.click(screen.getByRole('radio', { name: 'Invisible' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'presence.set')?.input).toEqual({ state: 'invisible' }));
  stop();
  desk.set(emptyDesk);
});

it('COL-01: a question before something risky names who has the thing open', async () => {
  await mock((api) => { api.stream('presence.watch', (_, c) => c.send({ off: false, mine: 'present', people: [kim] })); api.handle('demo.stop', (_, c) => c.confirm('Disrupt', 'website')); });
  const stop = startHere();
  const Stop = () => { const a = useAction('demo.stop'); return <><PeopleButton className="" /><Button onClick={() => a.run({})}>Stop it</Button></>; };
  renderIn(<Stop />);
  await screen.findByRole('button', { name: /1 more person/ });
  await user.click(screen.getByRole('button', { name: 'Stop it' }));
  expect(within(await screen.findByRole('alertdialog')).getByText('Kim Example has “website” open now.')).toBeTruthy();
  stop();
});

it('COL-02: the owner always sees that a shell is shared, who types, and ends it with one click', async () => {
  const mine: SharedShell = { id: 's1', title: 'Logs', mine: true, may: 'own', raised: false, until: '', owner: 'Robin', held: false, people: [{ person: 'kim', name: 'Kim Example', may: 'type', here: true, colour: 1, typing: true }] };
  const s = await mock((api) => { api.stream('share.watch', (_, c) => c.send(mine)); api.handle('share.end', () => ({})); });
  shares.set([mine]);
  renderIn(<SharingBanner />);
  expect(await screen.findByText(/Kim Example types in it now, with your rights/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'End sharing' }));
  await waitFor(() => expect(screen.queryByText(/You share/)).toBeNull());
  expect(s.log.some((l) => l.action === 'share.end')).toBe(true);
});
