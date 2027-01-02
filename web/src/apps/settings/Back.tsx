import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { defaultLook, format, invalidate, notify, setLook, useAction, useCan, useLook, useWish, wish, type Look } from '@/sdk';
import { Button, Checkbox, Dialog, Disclosure, Field, Form, List, Notice, Section, TextArea, Time, View } from '@/ui';
import type { Setting, Value } from './types.ts';
import { groupName, groupOf, say, who } from './words.ts';

/** What shall go back, and how far. The server makes the plan. */
export interface BackIn { area: 'own' | 'server'; to: 'before' | 'start' | 'copy'; scope: 'one' | 'group' | 'since' | 'all'; key?: string; group?: string; id?: number; since?: string; copy?: string; connection?: boolean }
interface Item { key: string; name: string; now: Value; value: Value; start?: boolean; nearest?: boolean; was?: Value; with?: string; later?: number }
interface Left { key: string; name: string; why: 'gone' | 'right' | 'connection' }
interface Plan { items: Item[]; left: Left[]; held?: { code: string; message: string; data?: Record<string, unknown> }; light: boolean; mark: string }
type Do = BackIn & { mark: string; reason?: string };
interface Out { done: number; failed: Left[]; copy: string }
interface Kept { id: string; at: string; by: string; count: number }

const actionOf = (area: BackIn['area'], light: boolean) => (area === 'own' ? 'settings.back.own' : light ? 'settings.back.server' : 'settings.back.important');
export const lookChanged = (l: Look): (keyof Look)[] => (Object.keys(defaultLook) as (keyof Look)[]).filter((k) => k !== 'picture' && JSON.stringify(l[k]) !== JSON.stringify(defaultLook[k]));

/** Shows what changes before it changes, and puts it back as a new change (SET-05, SET-10). */
export function BackDialog({ want, title, settings, onClose }: { want: BackIn; title: string; settings: Setting[]; onClose: () => void }) {
  const t = useT('settings');
  const [connection, setConnection] = useState(false);
  const input = { ...want, ...(connection ? { connection } : {}) };
  const plan = useWish<Plan>('settings.back.look', input, { on: 'setting.changed' });
  return (
    <Dialog open onClose={onClose} title={title} description={t(want.to === 'start' ? 'back.startBody' : 'back.body')} size="large">
      <View state={plan} skeleton="text">{(p) => <Preview key={p.mark} p={p} want={input} connection={connection} onConnection={setConnection} settings={settings} onClose={onClose} />}</View>
    </Dialog>
  );
}

function Preview({ p, want, connection, onConnection, settings, onClose }: { p: Plan; want: BackIn; connection: boolean; onConnection: (v: boolean) => void; settings: Setting[]; onClose: () => void }) {
  const t = useT('settings');
  const look = useLook();
  const [reason, setReason] = useState('');
  // The look of the desktop lies with the layout, so it is put back here and not by the server.
  const own = want.area === 'own' && want.scope === 'all' && want.to === 'start' ? lookChanged(look) : [];
  const text = (key: string, v: Value | undefined) => say(t, settings.find((s) => s.key === key) ?? { key, kind: 'text' }, v);
  const count = p.items.length + own.length;
  const put = useAction<Do, Out>(actionOf(want.area, p.light), {
    invalidate: 'settings.*', faults: 'inline',
    ask: () => ({ title: t('back.ask', { count: p.items.length }), body: t('back.askBody'), verb: t('back.do', { count: p.items.length }), keep: t('back.keep') }),
    done: (out) => t('back.done', { count: out.done + own.length }),
    undo: (out) => async () => { if (own.length) setLook(look); await returnTo(want.area, out.copy, t); },
    onDone: (out) => {
      if (own.length) setLook({ ...defaultLook, picture: look.picture });
      if (out.failed.length) notify({ tone: 'warning', text: t('back.failed', { names: format.list(out.failed.map((f) => f.name)) }) });
      onClose();
    },
  });
  const submit = () => {
    if (p.items.length) return put.run({ ...want, mark: p.mark, reason: reason.trim() || undefined });
    setLook({ ...defaultLook, picture: look.picture });
    notify({ tone: 'success', text: t('back.done', { count }), undo: () => setLook(look) });
    return onClose();
  };
  const left = (why: Left['why']) => p.left.filter((l) => l.why === why).map((l) => l.name);
  return (
    <Form submit={t('back.do', { count })} onCancel={onClose} busy={put.busy} fault={put.fault} disabledReason={count ? undefined : t('back.nothing')} onSubmit={() => void submit()}>
      {!count && <p>{t('back.nothing')}</p>}
      {p.items.some((i) => i.later) && <Notice>{t('back.later')}</Notice>}
      {p.items.length > 0 && (
        <ul aria-label={t('back.list')} className="max-h-72 divide-y divide-line overflow-y-auto rounded-md border border-line">
          {p.items.map((i) => (
            <li key={i.key} className="px-3 py-2 [overflow-wrap:anywhere]">
              <p className="font-semibold">{i.name}</p>
              <p>{t('back.line', { old: text(i.key, i.now), new: text(i.key, i.value) })}{i.start && want.to !== 'start' && <span className="text-soft"> ({t('back.isStart')})</span>}</p>
              {i.nearest && <p className="text-small text-warning">{t('back.nearest', { was: text(i.key, i.was) })}</p>}
              {i.with && <p className="text-small text-soft">{t('back.with', { name: p.items.find((x) => x.key === i.with)?.name ?? i.with })}</p>}
              {!!i.later && <p className="text-small text-soft">{t('back.laterCount', { count: i.later })}</p>}
            </li>
          ))}
        </ul>
      )}
      {own.length > 0 && <p>{t('back.look', { names: format.list(own.map((k) => t(`look.${k}.name`))) })}</p>}
      {left('right').length > 0 && <Notice tone="warning" title={t('back.held', { count: left('right').length })}>{format.list(left('right'))}</Notice>}
      {left('gone').length > 0 && <p className="text-small text-soft">{t('back.gone', { names: format.list(left('gone')) })}</p>}
      {(left('connection').length > 0 || connection) && <Checkbox label={t('back.connection')} hint={connection ? t('back.connectionRisk') : t('back.connectionHint', { names: format.list(left('connection')) })} checked={connection} onChange={onConnection} />}
      {want.area === 'server' && p.items.length > 0 && (
        <Field label={t('dialog.reason')} hint={t('dialog.reasonHint')} check={() => (reason.trim().length > 500 ? t('dialog.reasonLong') : null)}><TextArea value={reason} onChange={setReason} rows={2} /></Field>
      )}
      <p className="text-soft">{t(want.area === 'own' ? 'back.safeOwn' : 'back.safe')}</p>
    </Form>
  );
}

/** Returns to a copy, including what was not in any list before. */
async function returnTo(area: BackIn['area'], copy: string, t: T) {
  const want: BackIn = { area, to: 'copy', scope: 'all', copy, connection: true };
  const p = await wish<Plan>('settings.back.look', want, { reading: true });
  if (!p.items.length) return;
  await wish(actionOf(area, p.light), { ...want, mark: p.mark }, { ask: { title: t('back.ask', { count: p.items.length }), body: t('back.askBody'), verb: t('back.do', { count: p.items.length }), keep: t('back.keep') } });
  invalidate('settings.*');
}

/** Values, groups or everything back to the standard (SET-10). */
export function StandardPage({ settings }: { settings: Setting[] }) {
  const t = useT('settings');
  const manage = useCan('server.settings');
  const look = useLook();
  const [open, setOpen] = useState<{ want: BackIn; title: string } | null>(null);
  const area = (personal: boolean) => {
    const a = personal ? 'own' : 'server';
    const changed = settings.filter((s) => s.personal === personal && s.changed && s.mayChange);
    const more = personal ? lookChanged(look).length : 0;
    const code = (s: Setting) => s.key.split('.')[0]!.toUpperCase();
    const groups = [...new Set(changed.map(code))].map((g) => [g, changed.filter((s) => code(s) === g)] as const);
    return (
      <div key={a} className="mb-6">
        <h3 className="mb-1 font-semibold">{t(personal ? 'you' : 'server')}</h3>
        <p className="mb-2 text-soft">{t('back.changed', { count: changed.length + more })}</p>
        <div className="flex flex-wrap gap-2">
          <Button disabledReason={changed.length + more ? undefined : t('back.nothing')} onClick={() => setOpen({ want: { area: a, to: 'start', scope: 'all' }, title: t(personal ? 'back.allOwn' : 'back.allServer') })}>{t(personal ? 'back.allOwn' : 'back.allServer')}</Button>
          {groups.map(([group, l]) => { const name = groupName(t, groupOf(l[0]!)); return <Button key={group} variant="quiet" onClick={() => setOpen({ want: { area: a, to: 'start', scope: 'group', group }, title: t('back.group', { name }) })}>{t('back.groupCount', { name, count: l.length })}</Button>; })}
        </div>
        <Copies area={a} settings={settings} />
      </div>
    );
  };
  return (
    <Section title={t('groups.back')} description={t('back.about')}>
      {area(true)}{manage && area(false)}
      {open && <BackDialog {...open} settings={settings} onClose={() => setOpen(null)} />}
    </Section>
  );
}

function Copies({ area, settings }: { area: BackIn['area']; settings: Setting[] }) {
  const t = useT('settings');
  const copies = useWish<{ copies: Kept[] }>('settings.copies', { area }, { on: 'setting.changed' });
  const [open, setOpen] = useState<Kept | null>(null);
  return (
    <div className="mt-3">
      <Disclosure title={t('back.copies')}>
        <View state={copies} isEmpty={(d) => !d.copies.length} empty={{ title: t('back.noCopies'), body: t('back.noCopiesBody') }}>
          {(d) => <List label={t('back.copies')} items={d.copies} itemKey={(c) => c.id} render={(c) => (
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div><Time at={c.at} as="dateTime" /><p className="text-small text-soft">{t('back.copyHas', { count: c.count, name: who(t, c.by) })}</p></div>
              <Button small aria-label={t('back.returnTo', { time: format.dateTime(c.at) })} onClick={() => setOpen(c)}>{t('back.return')}</Button>
            </div>
          )} />}
        </View>
      </Disclosure>
      {open && <BackDialog want={{ area, to: 'copy', scope: 'all', copy: open.id, connection: true }} title={t('back.returnTo', { time: format.dateTime(open.at) })} settings={settings} onClose={() => setOpen(null)} />}
    </div>
  );
}
