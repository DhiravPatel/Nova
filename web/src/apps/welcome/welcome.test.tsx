import { act, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import welcomeMock from './mock.ts';

const user = userEvent.setup();

it.each(['start', 'connection', 'doctor'])('%s has no problems for aids', async (tab) => {
  await mock(welcomeMock);
  await renderApp(app, { texts, params: { tab } });
  await screen.findAllByRole('heading');
  expect(await problems()).toEqual([]);
}, 60_000);

it('INS-14: every step can be skipped, and the list goes on where it was', async () => {
  const server = await mock(welcomeMock);
  const r = await renderApp(app, { texts });
  await user.click(await screen.findByRole('radio', { name: /With a small sample/ }));
  expect(await screen.findByText('0 of 5 steps')).toBeTruthy();
  act(() => server.emit('project.created', { kind: 'project', id: 'prj1', name: 'hello' }));
  expect(await screen.findByText('1 of 5 steps')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Skip' }));
  expect(await screen.findByText('2 of 5 steps')).toBeTruthy();
  r.unmount();
  await renderApp(app, { texts });
  expect(await screen.findByText('2 of 5 steps')).toBeTruthy();
  for (const n of [3, 4, 5]) {
    await user.click(screen.getByRole('button', { name: 'Skip' }));
    expect(await screen.findByText(`${n} of 5 steps`)).toBeTruthy();
  }
  expect(screen.getByText(/That was all/)).toBeTruthy();
});

it('INS-07: writes the command and moves to the next port', async () => {
  await mock(welcomeMock);
  await renderApp(app, { texts, params: { tab: 'connection' } });
  const command = await screen.findByRole('region', { name: 'Command for the tunnel' });
  expect(command.textContent).toBe('ssh -N -L 3000:127.0.0.1:8443 -L 8444:127.0.0.1:8444 -p 2222 robin@203.0.113.20');
  await user.click(screen.getByRole('button', { name: 'This port is taken' }));
  expect(screen.getByText(/Port 3000 is already used on your computer/)).toBeTruthy();
  expect(command.textContent).toContain('-L 3001:127.0.0.1:8443');
  expect(screen.getByRole('region', { name: 'Lines for the SSH settings' }).textContent).toContain('LocalForward 3001 127.0.0.1:8443\n  LocalForward 8444 127.0.0.1:8444');
  // Pasted text cannot smuggle a second command in.
  await user.clear(screen.getByLabelText('Address of the server'));
  await user.type(screen.getByLabelText('Address of the server'), 'host; rm -rf $HOME');
  expect(command.textContent).toMatch(/robin@hostrm-rfHOME$/);
});

it('INS-12: names one cause first', async () => {
  await mock(welcomeMock);
  await renderApp(app, { texts, params: { tab: 'doctor' } });
  await user.type(await screen.findByLabelText(/Address you tried/), 'http://203.0.113.20');
  await user.click(screen.getByRole('button', { name: 'Check connection' }));
  expect(await screen.findByText('2 problems were found. Fix this one first.')).toBeTruthy();
  expect(screen.getByText('Start the SSH tunnel and open http://localhost:8443.')).toBeTruthy();
});
