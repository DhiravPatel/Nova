import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import demoMock from './mock.ts';

const user = userEvent.setup();

it('restarts a service after one question', async () => {
  const server = await mock(demoMock);
  await renderApp(app, { texts, params: { search: 'nginx-10' } });
  await user.click(await screen.findByRole('button', { name: 'Actions for nginx-10' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Restart' }));
  await user.click(await screen.findByRole('button', { name: 'Restart nginx-10' }));
  expect(await screen.findByText('nginx-10 was restarted.')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'demo.restart')).toHaveLength(2);
  expect(await problems()).toEqual([]);
});

it.each(['services', 'live', 'forms', 'states'])('%s has no problems for aids', async (tab) => {
  await mock(demoMock);
  await renderApp(app, { texts, params: { tab } });
  await screen.findAllByRole('tab');
  expect(await problems()).toEqual([]);
});
