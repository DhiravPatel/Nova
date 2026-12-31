import { render, waitFor } from '@testing-library/react';
import { createRef } from 'react';
import { expect, it, vi } from 'vitest';
import { complete, SqlEditor, type SqlEditorHandle, type Words } from './index.ts';

const words: Words = { schemas: ['public'], tables: [{ schema: 'public', name: 'orders', columns: ['id', 'customer_id', 'total'] }, { schema: 'public', name: 'customers', columns: ['id', 'email', 'Full Name'] }] };
const at = (text: string) => { const i = text.indexOf('|'); const whole = text.replace('|', ''); return complete(whole.slice(0, i), whole, words); };

it('offers tables after from, columns after a short name, and joins after on', () => {
  expect(at('select * from cu|').list.map((p) => p.label)).toEqual(['orders', 'customers', 'public']);
  expect(at('select * from cu|').typed).toBe(2);
  expect(at('select c.| from customers c').list.map((p) => p.label)).toEqual(['id', 'email', '"Full Name"']);
  expect(at('select * from orders o join customers c on |').list[0]).toEqual({ label: 'o.customer_id = c.id', kind: 'join' });
  expect(at('select * from public.|').list.map((p) => p.label)).toEqual(['orders', 'customers']);
  expect(at('select tot| from orders where x').list[0]!.label).toBe('id');
});

it('shows a text, marks the place of an error and reports what was typed', async () => {
  const name = 'Query';
  const change = vi.fn();
  const ref = createRef<SqlEditorHandle>();
  const ui = (value: string, wrong: { from: number; to: number } | null = null) => <SqlEditor ref={ref} label={name} kind="postgresql" value={value} onChange={change} words={words} wrong={wrong} />;
  const r = render(ui('select emial'));
  const box = r.getByRole('textbox', { name: 'Query' });
  expect(box.textContent).toBe('select emial');
  r.rerender(ui('select emial', { from: 7, to: 12 }));
  await waitFor(() => expect(r.container.querySelector('.nova-wrong')?.textContent).toBe('emial'));
  expect(ref.current!.selection()).toBeNull();
  ref.current!.insert('-- ');
  expect(change).toHaveBeenCalledWith('-- select emial');
});
