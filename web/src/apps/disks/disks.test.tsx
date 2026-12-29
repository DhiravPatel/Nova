import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import { areas } from './areas.ts';
import texts from './en.json';
import app from './index.ts';
import disksMock from './mock.ts';

const user = userEvent.setup();
const fill = (s: Awaited<ReturnType<typeof mock>>) => s.answer('mock.disks.fill', {}, undefined, undefined, 'http');

it('STO-01-T01: gives a date instead of a percentage and explains the numbers', async () => {
  const s = await mock(disksMock);
  await renderApp(app, { texts });
  expect(await screen.findByText(/Probably full on .*, in 15 days, growing by 410 MB per day/)).toBeTruthy();
  expect(screen.getByText('3.1 GB belong to deleted files that are still in use.')).toBeTruthy();
  expect(screen.getByText(/close them: java/)).toBeTruthy();
  expect(screen.getByText('This disk does not answer.')).toBeTruthy();
  await user.click(screen.getAllByRole('button', { name: 'More about this disk' })[0]!);
  expect(screen.getByText(/only for the administrator/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('combobox', { name: 'Forecast from the last' }));
  await user.click(await screen.findByRole('option', { name: '90 days' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'disks.list' && (l.input as { days: number }).days === 90)).toBe(true));
});

it('STO-02: counts, names the culprit and what could not be read', async () => {
  await mock(disksMock);
  const w = await renderApp(app, { texts, params: { tab: 'map' } });
  await user.click(await screen.findByRole('button', { name: 'Count now' }));
  expect(await screen.findByText('2 folders could not be read, 3.1 GB.', {}, { timeout: 4000 })).toBeTruthy();
  expect(await problems()).toEqual([]);
  const row = (n: RegExp) => screen.findByRole('row', { name: n });
  await user.click(await row(/^var/));
  expect(w.params().at).toEqual(['var']);
  await user.click(screen.getByRole('combobox', { name: 'Order' }));
  await user.click(await screen.findByRole('option', { name: 'By growth' }));
  await waitFor(() => expect(screen.getAllByRole('row')[1]!.textContent).toMatch(/^logLogs/));
  expect((await row(/^log/)).textContent).toContain('+6.2 GB');
});

it('STO-04: leads through the rescue', async () => {
  const s = await mock(disksMock);
  await fill(s);
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Rescue this disk' }));
  await user.click(await screen.findByRole('button', { name: 'Release the reserve' }));
  expect((await screen.findAllByText('The reserve is released.')).length).toBeGreaterThan(0);
  expect(screen.getByText('“import” is writing 80 MB per second.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Pause import' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Pause import' }));
  expect(await screen.findByText('“import” is paused.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Free 11.2 GB' }));
  const d = await screen.findByRole('alertdialog');
  expect(within(d).getByText(/Only the last 1 MB stay/)).toBeTruthy();
  await user.type(within(d).getByRole('textbox'), '/');
  await user.click(within(d).getByRole('button', { name: 'Free 11.2 GB' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText('11.2 GB were freed.')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'disks.clean').at(-1)!.input).toEqual({ mount: '/', ids: ['g1'] });
});

it('STO-04-T06: does not offer the rescue without the right', async () => {
  const s = await mock(disksMock);
  onlyPermissions(s, ['storage.read']);
  await fill(s);
  await renderApp(app, { texts, params: { tab: 'rescue' } });
  expect(await screen.findByText('This disk is full. Programs may stop working.')).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Rescue' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Rescue this disk' })).toBeNull();
});

it('draws areas that fill the picture without overlapping', () => {
  const b = areas([6, 6, 4, 3, 2, 2, 1], (x) => x, 600, 400);
  expect(b.reduce((n, x) => n + x.w * x.h, 0)).toBeCloseTo(240_000);
  for (const x of b) {
    expect(x.w * x.h).toBeCloseTo((x.item / 24) * 240_000);
    expect(x.x + x.w).toBeLessThanOrEqual(600.001);
    expect(x.y + x.h).toBeLessThanOrEqual(400.001);
    expect(Math.max(x.w / x.h, x.h / x.w)).toBeLessThan(4);
    for (const y of b) if (x !== y) expect(x.x < y.x + y.w - 0.001 && y.x < x.x + x.w - 0.001 && x.y < y.y + y.h - 0.001 && y.y < x.y + x.h - 0.001).toBe(false);
  }
  expect(areas([], (x: number) => x, 10, 10)).toEqual([]);
});
