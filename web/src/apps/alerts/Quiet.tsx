import { BellOff, Clock, Pencil, Plus, Square } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useCan, useMe, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Combobox, Dialog, Disclosure, Empty, Field, Form, List, Menu, NumberInput, Page, Section, Segmented, Select, State, Switch, TextInput, Toolbar, View } from '@/ui';
import { tones, windowFor, type Choices, type QuietTime, type Rules } from './types.ts';

/** Times are shown and entered in the zone of the person; Core repeats them in that zone, also over a change of the clocks. */
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
// 2023-01-01 was a Sunday.
const dayName = (d: number) => new Intl.DateTimeFormat('en', { weekday: 'long', timeZone: 'UTC' }).format(Date.UTC(2023, 0, 1 + d));
const title = (t: T, w: QuietTime) => (w.for === 'server' ? t('quiet.for.server') : t('quiet.of', { kind: t(`quiet.for.${w.for}`), name: w.target.name }));
/** For input fields: the local day and time. */
const pad = (n: number) => String(n).padStart(2, '0');
const dayOf = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const timeOf = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;

/** Quiet times and maintenance (ALR-06). */
export function Quiet() {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const manage = useCan('alerts.manage');
  const list = useWish<QuietTime[]>('alerts.windows', {}, { on: 'alert.*', everyMs: 30_000, keep: true });
  const edited = typeof params.window === 'string' && params.add !== true ? list.data?.find((w) => w.id === params.window && w.change && !w.auto) : undefined;
  const now = (l: QuietTime[]) => l.filter((w) => w.open);
  const later = (l: QuietTime[]) => l.filter((w) => !w.open && w.next);
  const over = (l: QuietTime[]) => l.filter((w) => !w.open && !w.next);
  return (
    <Page padded toolbar={manage && <Toolbar label={t('tab.quiet')}><Button icon={Plus} onClick={() => setParams({ add: true, window: undefined })}>{t('quiet.add')}</Button></Toolbar>}>
      <View state={list} skeleton="cards">
        {(l) => l.length === 0 ? <Empty icon={BellOff} title={t('quiet.empty')} body={t('quiet.emptyBody')} action={manage ? { label: t('quiet.add'), run: () => setParams({ add: true }) } : undefined} /> : (
          <>
            {([['now', now(l)], ['later', later(l)], ['over', over(l)]] as const).filter(([, x]) => x.length > 0).map(([id, x]) => (
              <Section key={id} title={t(`quiet.${id}`)}><div className="flex flex-col gap-3">{x.map((w) => <One key={w.id} w={w} />)}</div></Section>
            ))}
          </>
        )}
      </View>
      {manage && (params.add === true || edited) && <Plan key={edited?.id ?? 'new'} w={edited} onClose={() => setParams({ add: undefined, window: undefined })} />}
    </Page>
  );
}

function One({ w }: { w: QuietTime }) {
  const t = useT('alr');
  const { setParams } = useWindow();
  const o = { invalidate: 'alerts.windows' };
  const extend = useAction<{ id: string; minutes: number }, QuietTime>('alerts.window.extend', { ...o, done: (x) => t('quiet.extended', { time: format.dateTime(x.until) }) });
  const end = useAction<{ id: string }>('alerts.window.end', { ...o, done: () => t('quiet.ended') });
  const when = w.repeat ? t(`quiet.when.${w.repeat}`, { days: format.list((w.days ?? []).map(dayName)), from: format.time(w.from), until: format.time(w.until), end: format.date(w.end), zone }) : t('quiet.when.once', { from: format.dateTime(w.from), until: format.dateTime(w.until) });
  return (
    <article aria-label={title(t, w)} className="flex flex-col gap-2 rounded-md border border-line bg-raised p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-semibold [overflow-wrap:anywhere]">{title(t, w)}</h3>
        {w.hold && <Badge tone="warning">{t('quiet.holds')}</Badge>}
        {w.auto && <Badge>{t('quiet.auto')}</Badge>}
      </div>
      <p>{w.reason} <span className="text-soft">{t('quiet.by', { name: w.by })}</span></p>
      <p className="text-soft">{when}{w.repeat && w.next && !w.open && ` ${t('quiet.next', { time: format.dateTime(w.next) })}`}{w.repeat && w.open && w.nextUntil && ` ${t('quiet.openUntil', { time: format.dateTime(w.nextUntil) })}`}</p>
      {w.still > 0 && <p><State tone="warning">{t('quiet.still', { count: w.still })}</State></p>}
      {w.kept.length > 0 && (
        <Disclosure title={t('quiet.kept', { count: w.kept.length })}>
          <List label={t('quiet.kept', { count: w.kept.length })} items={w.kept} itemKey={(k) => k.at + k.rule + k.object.id} render={(k) => <span className="flex flex-wrap gap-x-3"><State tone={tones[k.severity]}>{t(`severity.${k.severity}`)}</State><span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{k.title}</span><span className="text-soft">{format.dateTime(k.at)}</span></span>} />
        </Disclosure>
      )}
      {w.change && (
        <div className="flex flex-wrap gap-2">
          {!w.repeat && <Menu trigger={<Button icon={Clock} busy={extend.busy}>{t('quiet.extend')}</Button>} items={[30, 60, 120, 480].map((m) => ({ label: format.duration(m * 60_000), run: () => extend.run({ id: w.id, minutes: m }) }))} />}
          {(w.open || w.next) && <Button icon={Square} busy={end.busy} onClick={() => end.run({ id: w.id })}>{t(w.open ? 'quiet.end' : 'quiet.cancel')}</Button>}
          {!w.auto && <Button variant="quiet" icon={Pencil} onClick={() => setParams({ window: w.id, add: undefined })}>{t('quiet.change')}</Button>}
        </div>
      )}
    </article>
  );
}

interface PlanIn { id: string; for: QuietTime['for']; target: string; from: string; minutes: number; repeat: string; days: number[]; zone: string; end: string; hold: boolean; reason: string }

function Plan({ w, onClose }: { w?: QuietTime; onClose: () => void }) {
  const t = useT('alr');
  const me = useMe().person;
  const choices = useWish<Choices>('alerts.choices');
  const rules = useWish<Rules>('alerts.rules');
  const [of, setOf] = useState<QuietTime['for']>(w?.for ?? 'project');
  const [target, setTarget] = useState<string | null>(w?.target.id ?? null);
  const [when, setWhen] = useState<'now' | 'later' | 'daily' | 'weekly'>(w ? (w.repeat ?? 'later') : 'now');
  const begin = w ? new Date(w.from) : new Date(Date.now() + 3_600_000);
  const [day, setDay] = useState(dayOf(begin));
  const [clock, setClock] = useState(timeOf(begin));
  const [minutes, setMinutes] = useState<number | null>(w ? Math.round((Date.parse(w.until) - Date.parse(w.from)) / 60_000) : 60);
  const [days, setDays] = useState<number[]>(w?.days ?? [1]);
  const [end, setEnd] = useState(dayOf(w?.repeat ? new Date(w.end) : new Date(Date.now() + 90 * 86_400_000)));
  const [hold, setHold] = useState(w?.hold ?? false);
  const [reason, setReason] = useState(w?.reason ?? '');
  const save = useAction<PlanIn, QuietTime>('alerts.window.set', { faults: 'inline', invalidate: 'alerts.windows', done: (x) => t('quiet.saved', { time: format.dateTime(x.until) }), onDone: onClose });
  const c = choices.data;
  const whole = (c?.people.length ?? 0) > 1 || (c?.events.length ?? 0) > 0;
  const options = { server: [], project: c?.projects ?? [], rule: (rules.data?.rules ?? []).map((r) => ({ id: r.id, name: r.name })), person: c?.people.length ? c.people : [{ id: me.id, name: me.name }] }[of];
  const chosen = target ?? (of === 'person' ? me.id : (options[0]?.id ?? ''));
  const there = options.some((o) => o.id === chosen);
  const repeated = when === 'daily' || when === 'weekly';
  const send = () => {
    if (minutes === null || (of !== 'server' && !there)) return;
    const from = when === 'now' ? '' : new Date(`${day}T${clock}`).toISOString();
    return save.run({ id: w?.id ?? '', for: of, target: of === 'server' ? '' : chosen, from, minutes, repeat: repeated ? when : '', days: when === 'weekly' ? days : [], zone: repeated ? zone : '', end: repeated && end ? new Date(`${end}T23:59:59`).toISOString() : '', hold, reason });
  };
  const good = () => (when === 'now' || !Number.isNaN(Date.parse(`${day}T${clock}`)) ? null : t('quiet.badTime'));
  return (
    <Dialog open sticky onClose={onClose} title={w ? t('quiet.changeTitle') : t('quiet.add')} description={t('quiet.hint')}>
      <Form submit={t('quiet.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={send} disabledReason={of !== 'server' && options.length === 0 ? t('quiet.noTarget') : undefined}>
        <Field label={t('quiet.forLabel')} required hint={t('quiet.forHint')}><Select value={of} onChange={(x) => { setOf(x); setTarget(null); }} options={windowFor.filter((x) => whole || x === 'project' || x === 'person').map((x) => ({ value: x, label: t(`quiet.for.${x}`), hint: t(`quiet.forText.${x}`) }))} /></Field>
        {of !== 'server' && options.length > 0 && <Field label={t(`quiet.for.${of}`)} required><Combobox strict value={chosen} onChange={setTarget} options={options.map((o) => ({ value: o.id, label: o.name }))} /></Field>}
        <Field label={t('quiet.whenLabel')} required><Segmented label={t('quiet.whenLabel')} value={when} onChange={setWhen} options={(['now', 'later', 'daily', 'weekly'] as const).map((x) => ({ value: x, label: t(`quiet.begin.${x}`) }))} /></Field>
        {when !== 'now' && (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t(repeated ? 'quiet.firstDay' : 'quiet.day')} required check={good}><TextInput type="date" value={day} onChange={setDay} /></Field>
            <Field label={t('quiet.time')} required hint={t('quiet.timeHint', { zone })} check={good}><TextInput value={clock} onChange={setClock} /></Field>
          </div>
        )}
        {when === 'weekly' && <div role="group" aria-label={t('quiet.days')} className="flex flex-wrap gap-x-4 gap-y-1">{[1, 2, 3, 4, 5, 6, 0].map((d) => <Checkbox key={d} label={dayName(d)} checked={days.includes(d)} onChange={(on) => setDays((l) => (on ? [...l, d] : l.filter((x) => x !== d)))} />)}</div>}
        <Field label={t('quiet.length')} required hint={t('quiet.lengthHint')}><NumberInput value={minutes} onChange={setMinutes} min={5} max={43_200} unit={t('floods.minutes')} /></Field>
        {repeated && <Field label={t('quiet.lastDay')} required hint={t('quiet.lastDayHint')}><TextInput type="date" value={end} onChange={setEnd} /></Field>}
        <Field label={t('quiet.reason')} required hint={t('quiet.reasonHint')}><TextInput value={reason} onChange={setReason} /></Field>
        <Switch label={t('quiet.hold')} hint={t('quiet.holdHint')} checked={hold} onChange={setHold} />
      </Form>
    </Dialog>
  );
}
