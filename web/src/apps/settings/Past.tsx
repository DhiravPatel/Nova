import { useState } from 'react';
import { useT } from '@/i18n';
import { can, dayOf, momentOf, notifyFault, useWindow, useWish, wish, zoneName, zoneNow } from '@/sdk';
import { Button, Dialog, Field, Form, List, Notice, Section, Segmented, Select, TextInput, Time, View } from '@/ui';
import { BackDialog, type BackIn } from './Back.tsx';
import { ChangeDialog, useSet } from './Row.tsx';
import type { Change, History, Setting } from './types.ts';
import { say, who } from './words.ts';

/** Every change with the person, the time and a way back. */
export function PastPage({ settings, only }: { settings: Setting[]; only?: string }) {
  const t = useT('settings');
  const { params, setParams } = useWindow();
  const server = can('server.settings');
  const scope = server && params.scope !== 'own' ? 'server' : 'own';
  const input = { scope, ...(only ? { key: only } : {}) };
  const id = JSON.stringify(input);
  const first = useWish<History>('settings.history', input, { on: 'setting.changed' });
  const [more, setMore] = useState<{ id: string; pages: History[] }>({ id, pages: [] });
  const [busy, setBusy] = useState(false);
  const [moment, setMoment] = useState(false);
  const [back, setBack] = useState<{ want: BackIn; title: string } | null>(null);
  const pages = more.id === id ? more.pages : [];
  const last = pages.at(-1) ?? first.data;
  const seen = new Set<number>();
  const list = [first.data, ...pages].flatMap((p) => p?.changes ?? []).filter((c) => !seen.has(c.id) && seen.add(c.id));
  const older = async () => {
    setBusy(true);
    try {
      const p = await wish<History>('settings.history', { ...input, before: last?.next }, { reading: true });
      setMore((m) => ({ id, pages: [...(m.id === id ? m.pages : []), p] }));
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  // Changes that were made together stand together.
  const groups: Change[][] = [];
  for (const c of list) {
    const g = groups.at(-1);
    if (c.batch && g?.[0]!.batch === c.batch) g.push(c);
    else groups.push([c]);
  }
  const name = settings.find((s) => s.key === only)?.name ?? only;
  return (
    <Section title={t('groups.history')} actions={server && <Segmented label={t('past.scope')} value={scope} onChange={(v) => setParams({ scope: v, key: undefined })} options={[{ value: 'server', label: t('past.server') }, { value: 'own', label: t('past.own') }]} />}>
      {only && <div className="mb-3"><Notice action={{ label: t('past.all'), run: () => setParams({ key: undefined }) }}>{t('past.only', { name })}</Notice></div>}
      <View state={{ ...first, data: first.data && groups }} isEmpty={(l) => !l.length} empty={{ title: t('past.empty'), body: t('past.emptyBody') }}>
        {(l) => (
          <>
            {!only && <div className="mb-3"><Button onClick={() => setMoment(true)}>{t('past.since')}</Button></div>}
            <List label={t('groups.history')} items={l} itemKey={(g) => String(g[0]!.id)} render={(g) => g.length > 1 ? (
              <div>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="font-semibold">{t('past.together', { count: g.length })}</p>
                  <Button small onClick={() => setBack({ want: { area: scope, to: 'before', scope: 'group', id: g.at(-1)!.id }, title: t('past.putAll', { count: g.length }) })}>{t('past.putAll', { count: g.length })}</Button>
                </div>
                <ul className="mt-1 border-l-2 border-line pl-3">{g.map((c) => <li key={c.id} className="py-1"><Entry c={c} s={settings.find((s) => s.key === c.key)} /></li>)}</ul>
              </div>
            ) : <Entry c={g[0]!} s={settings.find((s) => s.key === g[0]!.key)} onBack={(c, n) => setBack({ want: { area: scope, to: 'before', scope: 'one', id: c.id }, title: t('past.putOne', { name: n }) })} newest={list} />} />
          </>
        )}
      </View>
      {last?.next ? <div className="mt-3"><Button busy={busy} onClick={() => void older()}>{t('past.older')}</Button></div> : null}
      {moment && <Moment onClose={() => setMoment(false)} onChoose={(since, title) => { setMoment(false); setBack({ want: { area: scope, to: 'before', scope: 'since', since }, title }); }} />}
      {back && <BackDialog {...back} settings={settings} onClose={() => setBack(null)} />}
    </Section>
  );
}

const day = 86_400_000;
const time = /^([01]\d|2[0-3]):[0-5]\d$/;

/** On bad days nobody knows which of the changes it was. */
function Moment({ onChoose, onClose }: { onChoose: (since: string, title: string) => void; onClose: () => void }) {
  const t = useT('settings');
  const [now] = useState(Date.now);
  const [choice, setChoice] = useState<'hour' | 'today' | 'yesterday' | 'week' | 'own'>('yesterday');
  const [date, setDate] = useState(dayOf(now - day));
  const [hour, setHour] = useState('12:00');
  const at = { hour: now - day / 24, today: momentOf(dayOf(now), '00:00'), yesterday: momentOf(dayOf(now - day), '12:00'), week: now - 7 * day, own: momentOf(date, hour) }[choice];
  return (
    <Dialog open onClose={onClose} title={t('past.since')} description={t('past.sinceBody')}>
      <Form submit={t('past.sinceLook')} onCancel={onClose} onSubmit={() => onChoose(new Date(at).toISOString(), t('past.sinceTitle'))}>
        <Field label={t('past.moment')}><Select value={choice} onChange={setChoice} options={(['hour', 'today', 'yesterday', 'week', 'own'] as const).map((v) => ({ value: v, label: t(`past.moments.${v}`) }))} /></Field>
        {choice === 'own' && (
          <div className="flex flex-wrap gap-4">
            <Field label={t('past.date')} required check={() => (Number.isNaN(momentOf(date, '00:00')) || momentOf(date, '00:00') > now ? t('past.dateWrong') : null)}><TextInput type="date" value={date} onChange={setDate} /></Field>
            <Field label={t('past.time')} required hint={zoneName(zoneNow())} check={() => (!time.test(hour) ? t('look.quiet.time') : at > now ? t('past.dateWrong') : null)}><TextInput mono maxLength={5} value={hour} onChange={setHour} /></Field>
          </div>
        )}
        {!Number.isNaN(at) && at <= now && <p className="text-soft"><Time at={at} as="dateTime" /></p>}
      </Form>
    </Dialog>
  );
}

function Entry({ c, s, onBack, newest = [] }: { c: Change; s?: Setting; onBack?: (c: Change, name: string) => void; newest?: Change[] }) {
  const t = useT('settings');
  const d = s ?? { key: c.key, kind: 'text' as const, unit: undefined };
  const text = (v: Change['old']) => (v === undefined ? (s ? say(t, s, s.default) : t('past.start')) : say(t, d, v));
  // A newer change builds on this one, or the value may no longer exist: then a look at the plan comes first.
  const plain = s && !newest.some((x) => x.key === c.key && x.id > c.id) && fits(s, c.old);
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0 flex-1 basis-60">
        <p className="[overflow-wrap:anywhere]">{t('past.line', { name: s?.name ?? c.name, old: text(c.old), new: text(c.new) })}</p>
        <p className="text-small text-soft">{c.by ? who(t, c.byName) : t('byNovaName')} · <Time at={c.at} /></p>
        {c.reason && <p className="text-small text-soft [overflow-wrap:anywhere]">{t('past.reason', { reason: c.reason })}</p>}
      </div>
      {s ? onBack && s.mayChange && (c.old ?? s.default) !== s.value && (plain ? <Back c={c} s={s} label={t('past.put', { value: text(c.old) })} /> : <Button small onClick={() => onBack(c, s.name)}>{t('past.put', { value: text(c.old) })}</Button>) : <span className="text-small text-soft">{t('past.gone')}</span>}
    </div>
  );
}

const fits = (s: Setting, v: Change['old']) => v === undefined || v === null || (s.kind === 'choice' ? !!s.options?.includes(String(v)) : s.kind === 'int' ? typeof v === 'number' && v >= (s.min ?? 0) && v <= (s.max ?? Infinity) : typeof v === (s.kind === 'bool' ? 'boolean' : 'string'));

function Back({ c, s, label }: { c: Change; s: Setting; label: string }) {
  const set = useSet(s);
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button small busy={set.busy} onClick={() => (s.light ? void set.run({ key: s.key, value: c.old ?? null }) : setOpen(true))}>{label}</Button>
      {open && <ChangeDialog s={s} first={c.old ?? s.default} onClose={() => setOpen(false)} />}
    </>
  );
}
