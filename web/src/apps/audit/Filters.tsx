import { Bookmark, SlidersHorizontal, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Button, Checkbox, Dialog, Field, Form, Menu, Popover, Select, TextInput, type MenuItem } from '@/ui';
import type { Chosen, Filter } from './types.ts';

const risks = ['View', 'Change', 'Disrupt', 'Destroy', 'Critical'];

/** The rarer filters. */
export function MoreFilters({ now, put }: { now: Chosen; put: (c: Chosen) => void }) {
  const t = useT('audit');
  const [address, setAddress] = useState(now.address ?? '');
  const used = [now.address, now.risk, now.from, now.to].filter(Boolean).length;
  const day = (s?: string) => (s ? new Date(s).toLocaleDateString('sv') : '');
  // A day begins and ends by the clock of the person.
  const moment = (d: string, end: boolean) => (d ? new Date(`${d}T${end ? '23:59:59' : '00:00:00'}`).toISOString() : undefined);
  const range = (k: 'from' | 'to') => (v: string) => {
    const next = { from: now.from, to: now.to, [k]: moment(v, k === 'to') };
    put({ ...next, time: next.from || next.to ? 'own' : undefined });
  };
  return (
    <Popover label={t('more.open')} onOpenChange={(o) => (o ? setAddress(now.address ?? '') : address !== (now.address ?? '') && put({ address: address || undefined }))}
      trigger={<Button icon={SlidersHorizontal} variant={used ? 'primary' : undefined}>{t('more.open')}</Button>}>
      <div className="flex flex-col gap-3">
        <Field label={t('more.address')} hint={t('more.addressHint')}><TextInput mono value={address} onChange={setAddress} maxLength={64} onEnter={() => put({ address: address || undefined })} /></Field>
        <Field label={t('more.risk')}><Select value={now.risk ?? 'all'} onChange={(v) => put({ risk: v === 'all' ? undefined : v })} options={[{ value: 'all', label: t('more.anyRisk') }, ...risks.map((r) => ({ value: r, label: t(`risk.${r}`) }))]} /></Field>
        <Field label={t('more.from')}><TextInput type="date" value={day(now.from)} onChange={range('from')} /></Field>
        <Field label={t('more.to')}><TextInput type="date" value={day(now.to)} onChange={range('to')} /></Field>
      </div>
    </Popover>
  );
}

export function SavedFilters({ now, apply }: { now: Chosen; apply: (c: Chosen) => void }) {
  const t = useT('audit');
  const state = useWish<{ filters: Filter[]; share: boolean }>('audit.filters');
  const [open, setOpen] = useState(false);
  const remove = useAction<{ id: string; name: string }>('audit.filters.remove', {
    done: (_, i) => t('saved.removed', { name: i.name }), invalidate: 'audit.filters',
    undo: (_, i) => { const f = list.find((x) => x.id === i.id); return f ? { action: 'audit.filters.save', input: { name: f.name, shared: f.shared, chosen: f.chosen } } : null; },
  });
  const list = state.data?.filters ?? [];
  const mine = list.filter((f) => f.mine);
  const items: MenuItem[] = [
    ...list.map((f) => ({ label: f.mine || !f.by ? f.name : t('saved.by', { name: f.name, by: f.by }), icon: Bookmark, run: () => apply(f.chosen) })),
    ...(list.length ? [] : [{ label: state.fault?.message ?? t('saved.none'), disabledReason: ' ' }]),
    'divider',
    { label: t('saved.save'), run: () => setOpen(true) },
    ...mine.map((f) => ({ label: t('saved.remove', { name: f.name }), icon: Trash2, danger: true, run: () => void remove.run({ id: f.id, name: f.name }) })),
  ];
  return (
    <>
      <Menu label={t('saved.open')} trigger={<Button icon={Bookmark}>{t('saved.open')}</Button>} items={items} />
      {open && <Save now={now} share={!!state.data?.share} onClose={() => setOpen(false)} />}
    </>
  );
}

function Save({ now, share, onClose }: { now: Chosen; share: boolean; onClose: () => void }) {
  const t = useT('audit');
  const [name, setName] = useState('');
  const [shared, setShared] = useState(false);
  const save = useAction<{ name: string; shared: boolean; chosen: Chosen }, Filter>('audit.filters.save', { faults: 'inline', invalidate: 'audit.filters', done: (f) => t('saved.done', { name: f.name }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('saved.save')}>
      <Form submit={t('saved.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => void save.run({ name: name.trim(), shared, chosen: now })}>
        <Field label={t('saved.name')} required check={() => (name.trim() ? null : t('saved.nameShort'))}><TextInput autoFocus value={name} onChange={setName} maxLength={60} /></Field>
        {share && <Checkbox checked={shared} onChange={setShared} label={t('saved.shared')} hint={t('saved.sharedHint')} />}
      </Form>
    </Dialog>
  );
}
