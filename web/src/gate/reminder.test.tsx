import { render, waitFor } from '@testing-library/react';
import { beforeEach, expect, it } from 'vitest';
import { me } from '@/sdk/me.ts';
import { dismissNotice, notices } from '@/sdk/notices.ts';
import { mock } from '@/testing';
import Reminder from './reminder.tsx';

const recovery = (left: number, saved: boolean) => me.set((m) => m && { ...m, recovery: { left, saved } });
const texts = () => notices.get().map((n) => n.text);

beforeEach(async () => { localStorage.clear(); notices.set(() => []); await mock(); });

it('IAM-04-E1: reminds until the codes are saved', async () => {
  recovery(10, false);
  render(<Reminder />);
  await waitFor(() => expect(texts()).toEqual(['Your recovery codes were never checked, so they may not be saved.']));
  recovery(10, true);
  await waitFor(() => expect(texts()).toEqual([]));
  recovery(2, true);
  await waitFor(() => expect(texts()).toEqual(['Only 2 recovery codes are left.']));
});

it('IAM-04-E1: closing hides it for a week at most', async () => {
  recovery(0, false);
  const r = render(<Reminder />);
  await waitFor(() => expect(texts()).toHaveLength(1));
  dismissNotice(notices.get()[0]!.id);
  r.unmount();
  const again = render(<Reminder />);
  expect(texts()).toEqual([]);
  again.unmount();
  const key = Object.keys(localStorage).find((k) => k.startsWith('nova.recovery.'))!;
  expect(Number(localStorage.getItem(key))).toBeLessThanOrEqual(Date.now() + 7 * 24 * 3600_000);
  localStorage.setItem(key, String(Date.now() + 365 * 24 * 3600_000));
  render(<Reminder />);
  await waitFor(() => expect(texts()).toHaveLength(1));
});
