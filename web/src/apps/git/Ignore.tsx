import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, Dialog, Disclosure, Field, Form, Notice, TextInput, View } from '@/ui';
import type { IgnoreEntry, IgnoreLook, Why, Where } from './types.ts';

/** Which files stay out of version control: suggestions, own entries with a preview, and why a file is ignored. */
export function IgnoreDialog({ where, onClose }: { where: Where; onClose: () => void }) {
  const t = useT('git');
  const [typed, setTyped] = useState('');
  const [asked, setAsked] = useState<string[]>([]);
  const look = useWish<IgnoreLook>('git.ignore.look', { ...where, ...(asked.length && { entries: asked }) }, { keep: true });
  const [chosen, setChosen] = useState<string[]>([]);
  const [mine, setMine] = useState<'all' | 'me'>('all');
  const [recorded, setRecorded] = useState<'' | 'leave' | 'remove'>('');
  const set = useAction<Record<string, unknown>, { added: string[]; removed: string[] }>('git.ignore.set', {
    faults: 'inline', invalidate: ['git.status', 'git.ignore.look', 'git.diff'], done: (o) => t(o.added.length ? 'list.added' : 'list.removed', { count: o.added.length || o.removed.length }),
    onDone: () => { setChosen([]); setAsked([]); setTyped(''); setRecorded(''); },
    undo: (o, i) => (i['recorded'] === 'remove' ? null : { action: 'git.ignore.set', input: { ...where, mine: i['mine'], ...(o.added.length ? { remove: o.added } : { add: o.removed, recorded: 'leave' }) } }),
  });
  const entries = look.data?.entries ?? [];
  const on = entries.filter((e) => chosen.includes(e.entry));
  const there = on.reduce((n, e) => n + e.recorded, 0);
  const add = (anyway?: boolean) => set.run({ ...where, add: chosen, mine: mine === 'me', ...(recorded && { recorded }), ...(anyway && { anyway }) });
  const preview = () => { const e = typed.trim(); if (e) { setAsked([e]); setChosen([e]); } };
  const f = set.fault;
  return (
    <Dialog open size="large" onClose={onClose} title={t('list.title')} description={t('list.body')}>
      <Form submit={t('list.go', { count: chosen.length })} busy={set.busy} fault={f?.code === 'GIT-16-E1' || f?.code === 'GIT-RECORDED' ? null : f} disabledReason={chosen.length === 0 ? t('list.none') : there > 0 && !recorded ? t('list.decide') : undefined} onCancel={onClose} onSubmit={() => add()}>
        {f?.code === 'GIT-16-E1' && <Notice tone="danger" title={f.message} action={{ label: t('list.anyway'), run: () => add(true) }}>{f.next}</Notice>}
        <div className="flex flex-wrap items-end gap-2"><div className="min-w-40 flex-1"><Field label={t('list.own')} hint={t('list.ownHint')}><TextInput mono value={typed} onChange={setTyped} onEnter={preview} /></Field></div><Button onClick={preview}>{t('list.preview')}</Button>
          {asked.length > 0 && <Button variant="quiet" onClick={() => { setAsked([]); setChosen([]); }}>{t('list.suggestions')}</Button>}</div>
        <View state={look} skeleton="text" isEmpty={(l) => l.entries.every((e) => e.has)} empty={{ title: t('list.complete') }}>
          {(l) => <ul className="flex max-h-72 flex-col gap-2 overflow-auto">{l.entries.filter((e) => !e.has).map((e) => <li key={e.entry}><Entry e={e} on={chosen.includes(e.entry)} onChange={(v) => setChosen((c) => (v ? [...c, e.entry] : c.filter((x) => x !== e.entry)))} /></li>)}</ul>}
        </View>
        {there > 0 && <Choice label={t('list.recorded', { count: there })} value={recorded as 'leave'} onChange={setRecorded} options={(['leave', 'remove'] as const).map((v) => ({ value: v, label: t(`list.rec.${v}`), hint: t(`list.recHint.${v}`) }))} />}
        <Choice label={t('list.whom')} value={mine} onChange={setMine} options={(['all', 'me'] as const).map((v) => ({ value: v, label: t(`list.who.${v}`), hint: t(`list.whoHint.${v}`) }))} />
        {look.data && <Disclosure title={t('list.present')}>
          {(['list', 'personal'] as const).map((k) => {
            const lines = look.data![k].split('\n').map((x) => x.trim()).filter((x) => x && !x.startsWith('#'));
            return <div key={k} className="mb-2"><h3 className="font-semibold">{t(`list.who.${k === 'list' ? 'all' : 'me'}`)}</h3>{lines.length === 0 ? <p className="text-soft">{t('list.nothing')}</p> : <ul>{lines.map((x, i) => <li key={`${x} ${i}`} className="flex items-center gap-2"><code className="min-w-0 flex-1 [overflow-wrap:anywhere]">{display(x)}</code><Button small variant="quiet" aria-label={t('list.removeOne', { entry: display(x) })} onClick={() => set.run({ ...where, remove: [x], mine: k === 'personal' })}>{t('list.remove')}</Button></li>)}</ul>}</div>;
          })}
        </Disclosure>}
        <WhyIgnored where={where} />
      </Form>
    </Dialog>
  );
}

function Entry({ e, on, onChange }: { e: IgnoreEntry; on: boolean; onChange: (v: boolean) => void }) {
  const t = useT('git');
  return (
    <div>
      <Checkbox checked={on} onChange={onChange} label={display(e.entry)} hint={[t('list.matches', { count: e.matches }), e.some.slice(0, 3).map(display).join(', ')].filter(Boolean).join(' ')} />
      {e.recorded > 0 && <p className="ps-7 text-small"><Badge tone="warning">{t('list.isRecorded', { count: e.recorded })}</Badge> {e.in.slice(0, 3).map(display).join(', ')}</p>}
      {e.important.length > 0 && <p className="ps-7 text-small text-danger">{t('list.important', { names: e.important.slice(0, 3).map(display).join(', ') })}</p>}
    </div>
  );
}

function WhyIgnored({ where }: { where: Where }) {
  const t = useT('git');
  const [path, setPath] = useState('');
  const [asked, setAsked] = useState('');
  const why = useWish<Why>('git.ignore.why', { ...where, path: asked }, { enabled: !!asked });
  return (
    <Disclosure title={t('list.why')}>
      <div className="flex flex-wrap items-end gap-2"><div className="min-w-40 flex-1"><Field label={t('list.path')}><TextInput mono value={path} onChange={setPath} onEnter={() => setAsked(path.trim())} /></Field></div><Button onClick={() => setAsked(path.trim())}>{t('list.ask')}</Button></div>
      {asked && <div className="mt-2"><View state={why} skeleton="text">{(w) => <p role="status">{w.recorded ? t('list.isIn') : w.ignored ? t('list.because', { entry: display(w.entry ?? ''), list: display(w.list ?? ''), line: w.line ?? 0 }) : t('list.not')}</p>}</View></div>}
    </Disclosure>
  );
}
