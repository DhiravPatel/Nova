import { Send } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Button, Checkbox, Combobox, Dialog, FaultNotice, Field, Form, Graph, List, Notice, NumberInput, Select, Switch, TextArea, TextInput, View } from '@/ui';
import { amount, conditions, type Choices, type Own as Rule, type OwnIn, type Preview, type Search, type Severity } from './types.ts';

const fresh: OwnIn = { id: '', name: '', condition: 'above', value: 'cpu', match: '', threshold: 80, margin: 0, forSeconds: 300, severity: 'warning', missing: 'quiet', explanation: '', first: '', people: [], channels: [], on: true };
const only = (r: OwnIn): OwnIn => ({
  id: r.id, name: r.name, condition: r.condition, value: r.value, match: r.match ?? '', ...(r.search && { search: r.search }), threshold: r.threshold, margin: r.margin, forSeconds: r.forSeconds, severity: r.severity, missing: r.missing, explanation: r.explanation, first: r.first, people: r.people, channels: r.channels, on: r.on,
});
/** People enter bytes in megabytes. */
const MB = 1_000_000;
const scale = (unit: string) => (unit === 'bytes' || unit === 'bytes/s' ? MB : 1);
const times = [0, 60, 300, 900, 1800, 3600, 21_600, 86_400];

/** A rule of one's own (ALR-02): the value, the limit on the real curve, how often it would have spoken, and what to do first. */
export function OwnRule({ rule, search, onClose }: { rule?: Rule; search?: Search; onClose: () => void }) {
  const t = useT('alr');
  const choices = useWish<Choices>('alerts.choices');
  return (
    <Dialog open sticky size="large" onClose={onClose} title={rule ? t('form.edit', { name: rule.name }) : t('own.add')}>
      <View state={choices} skeleton="text">{(c) => <Editor c={c} rule={rule} search={c.logs ? search : undefined} onClose={onClose} />}</View>
    </Dialog>
  );
}

function Editor({ c, rule, search, onClose }: { c: Choices; rule?: Rule; search?: Search; onClose: () => void }) {
  const t = useT('alr');
  const [r, setR] = useState<OwnIn>(() => (rule ? only(rule) : search ? { ...fresh, condition: 'log', value: '', threshold: 1, search } : { ...fresh, value: c.curves.some((x) => x.name === 'cpu') ? 'cpu' : (c.curves[0]?.name ?? '') }));
  const set = (more: Partial<OwnIn>) => setR((x) => ({ ...x, ...more }));
  const curve = c.curves.find((x) => x.name === r.value);
  const unit = r.condition === 'unusual' ? 'percent' : (curve?.unit ?? rule?.unit ?? '');
  const by = r.condition === 'unusual' ? 1 : scale(unit);
  const [limit, setLimit] = useState<number | null>(r.threshold / by);
  const put = (v: number | null, f = by) => {
    setLimit(v);
    if (v !== null) set({ threshold: v * f });
  };
  const event = r.condition === 'event';
  const log = r.condition === 'log';
  const numbers = !event && !log && r.condition !== 'missing';
  const choose = (value: string) => {
    const next = c.curves.find((x) => x.name === value);
    const f = r.condition === 'unusual' ? 1 : scale(next?.unit ?? '');
    setR((x) => ({ ...x, value, threshold: (limit ?? 0) * f }));
  };
  const pick = (condition: OwnIn['condition']) => {
    if (condition === 'log') {
      setLimit(1);
      return set({ condition, value: '', threshold: 1, forSeconds: Math.max(60, r.forSeconds || 300), search: r.search ?? { sources: [], text: '', levels: [] } });
    }
    const list = condition === 'event' ? c.events.map((e) => e.id) : c.curves.map((x) => x.name);
    const value = list.includes(r.value) ? r.value : (list[0] ?? '');
    const f = condition === 'unusual' ? 1 : scale(c.curves.find((x) => x.name === value)?.unit ?? '');
    const v = condition === 'unusual' ? 50 : (limit ?? 0);
    setLimit(v);
    set({ condition, value, search: undefined, threshold: v * f, forSeconds: condition === 'event' ? 0 : r.forSeconds || 300 });
  };
  const save = useAction<OwnIn & { anyway: boolean }, Rule>('alerts.own.save', { faults: 'inline', invalidate: ['alerts.rules', 'alerts.own.versions'], done: (o) => t('rules.saved', { name: o.name }), onDone: onClose });
  const often = save.fault?.code === 'ALR-02-E1' ? save.fault : null;
  const better = Number(often?.data?.better) || undefined;
  const toggle = (key: 'people' | 'channels', id: string, on: boolean) => set({ [key]: on ? [...r[key], id] : r[key].filter((x) => x !== id) });
  return (
    <Form submit={t('rules.save')} busy={save.busy} fault={often ? null : save.fault} onCancel={onClose} onSubmit={() => ((numbers || log) && limit === null ? undefined : save.run({ ...r, anyway: false }))}>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={t('own.condition')} required><Select value={r.condition} onChange={pick} options={conditions.filter((x) => (x === 'event' ? c.events.length > 0 : x === 'log' ? c.logs || log : c.curves.length > 0)).map((x) => ({ value: x, label: t(`own.when.${x}`), hint: t(`own.whenHint.${x}`) }))} /></Field>
        {log && <Field label={t('own.entries')} required hint={t('own.entriesHint')}><NumberInput value={limit} onChange={(v) => put(v, 1)} min={1} max={1_000_000} /></Field>}
        {!log && <Field label={t(event ? 'own.event' : 'own.value')} required>
          <Combobox strict value={r.value} onChange={choose} options={event ? c.events.map((e) => ({ value: e.id, label: e.name })) : [...c.curves.map((x) => ({ value: x.name, label: x.title })), ...(!curve && rule?.value === r.value ? [{ value: rule.value, label: rule.title }] : [])]} />
        </Field>}
        {numbers && <Field label={t(r.condition === 'unusual' ? 'own.over' : 'rules.threshold')} required><NumberInput value={limit} onChange={put} unit={by === MB ? t(unit === 'bytes/s' ? 'own.megabytesSecond' : 'own.megabytes') : t.has(`own.unit.${unit}`) ? t(`own.unit.${unit}`) : undefined} /></Field>}
        {event && <Field label={t('own.match')} hint={t('own.matchHint')}><TextInput value={r.match ?? ''} onChange={(match) => set({ match })} /></Field>}
        {!event && <Field label={t(log ? 'own.within' : 'own.for')} required hint={log ? undefined : t('own.forHint')}><Select value={String(r.forSeconds)} onChange={(v) => set({ forSeconds: Number(v) })} options={[...new Set([...times, r.forSeconds])].filter((s) => !log || s >= 60).sort((a, b) => a - b).map((s) => ({ value: String(s), label: s ? format.duration(s * 1000) : t('own.atOnce') }))} /></Field>}
        <Field label={t('col.severity')} required><Select<Severity> value={r.severity} onChange={(severity) => set({ severity })} options={(['notice', 'warning', 'critical'] as const).map((s) => ({ value: s, label: t(`severity.${s}`), hint: t(`own.severity.${s}`) }))} /></Field>
      </div>
      {log && <LogSearch s={r.search ?? { sources: [] }} set={(search) => set({ search })} />}
      <Past r={r} unit={log ? 'entries' : unit} known={log ? searching(r.search) : event ? c.events.some((e) => e.id === r.value) : !!curve || rule?.value === r.value} />
      {numbers && <Checkbox label={t('own.missing')} hint={t('own.missingHint')} checked={r.missing === 'alert'} onChange={(on) => set({ missing: on ? 'alert' : 'quiet' })} />}
      <Field label={t('rules.col.name')} required hint={t('own.nameHint')}><TextInput value={r.name} onChange={(name) => set({ name })} /></Field>
      <Field label={t('own.first')} required hint={t('own.firstHint')}><TextInput value={r.first} onChange={(first) => set({ first })} /></Field>
      <Field label={t('own.explanation')} hint={t('own.explanationHint')}><TextArea rows={2} value={r.explanation} onChange={(explanation) => set({ explanation })} /></Field>
      <div className="grid gap-4 sm:grid-cols-2">
        <div role="group" aria-label={t('own.people')}>
          <p className="mb-1 font-semibold">{t('own.people')}</p>
          <p className="mb-2 text-small text-soft">{r.people.length ? t('own.onlyThese') : t('own.everybody')}</p>
          <div className="flex max-h-40 flex-col gap-1 overflow-y-auto p-1">{c.people.map((p) => <Checkbox key={p.id} label={p.name} checked={r.people.includes(p.id)} onChange={(on) => toggle('people', p.id, on)} />)}</div>
        </div>
        <div role="group" aria-label={t('tab.channels')}>
          <p className="mb-1 font-semibold">{t('tab.channels')}</p>
          <p className="mb-2 text-small text-soft">{c.channels.length === 0 ? t('own.noChannels') : t(r.severity === 'critical' ? 'own.needsChannel' : 'own.someChannels')}</p>
          <div className="flex max-h-40 flex-col gap-1 overflow-y-auto p-1">{c.channels.map((p) => <Checkbox key={p.id} label={p.name} checked={r.channels.includes(p.id)} onChange={(on) => toggle('channels', p.id, on)} />)}</div>
        </div>
      </div>
      <Switch label={t('rules.active')} checked={r.on} onChange={(on) => set({ on })} />
      {often && (
        <Notice tone="warning" title={often.message}>
          <p>{often.next}</p>
          <div className="mt-2 flex flex-wrap gap-2">
            {better !== undefined && <Button small onClick={() => { put(better / by); save.clear(); }}>{t('own.useBetter', { value: amount(unit, better) })}</Button>}
            <Button small onClick={() => save.run({ ...r, anyway: true })}>{t('own.anyway')}</Button>
          </div>
        </Notice>
      )}
    </Form>
  );
}

const levels = { all: [], warnings: ['error', 'warning'], errors: ['error'] };
type Level = keyof typeof levels;
const levelOf = (s?: Search): Level => (s?.levels?.length ? (s.levels.includes('warning') ? 'warnings' : 'errors') : 'all');
const searching = (s?: Search): boolean => !!s && s.sources.length > 0 && (!!s.text?.trim() || !!s.levels?.length);

/** What a rule about logs looks for. The Log Center reads, and only numbers come here. */
function LogSearch({ s, set }: { s: Search; set: (s: Search) => void }) {
  const t = useT('alr');
  const list = useWish<{ sources: { key: string; kind: string; name: string; projectName?: string }[]; projects: { id: string; name: string }[] }>('logs.list', {}, { keep: true });
  const [first] = useState(s.sources);
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <div className="flex flex-col gap-4">
        <Field label={t('own.text')} hint={t('own.textHint')}><TextInput value={s.text ?? ''} onChange={(text) => set({ ...s, text })} /></Field>
        <Field label={t('own.level')}><Select<Level> value={levelOf(s)} onChange={(v) => set({ ...s, levels: levels[v] })} options={(['all', 'warnings', 'errors'] as const).map((v) => ({ value: v, label: t(`own.levels.${v}`) }))} /></Field>
      </div>
      <div role="group" aria-label={t('own.logs')}>
        <p className="mb-1 font-semibold">{t('own.logs')}</p>
        <View state={list} skeleton="text">
          {(d) => {
            const all = [...d.projects.map((p) => ({ key: `project:${p.id}`, name: t('own.wholeProject', { name: p.name }) })), ...d.sources.filter((x) => x.kind !== 'path').map((x) => ({ key: x.key, name: x.kind === 'journal' || x.kind === 'kernel' ? t(`own.${x.kind}`) : x.projectName ? `${x.name} (${x.projectName})` : x.name }))];
            const gone = first.filter((k) => !all.some((x) => x.key === k)).map((k) => ({ key: k, name: k.slice(k.indexOf(':') + 1) }));
            return <div className="flex max-h-40 flex-col gap-1 overflow-y-auto p-1">{[...all.filter((x) => first.includes(x.key)), ...gone, ...all.filter((x) => !first.includes(x.key))].map((x) => <Checkbox key={x.key} label={x.name} checked={s.sources.includes(x.key)} onChange={(on) => set({ ...s, sources: on ? [...s.sources, x.key] : s.sources.filter((k) => k !== x.key) })} />)}</div>;
          }}
        </View>
      </div>
    </div>
  );
}

/** The limit on the real curve, and how often the rule would have spoken. Asked again after a pause in typing. */
function Past({ r, unit, known }: { r: OwnIn; unit: string; known: boolean }) {
  const t = useT('alr');
  // Only what changes the answer; names and recipients do not.
  const key = JSON.stringify({ ...fresh, id: r.id, condition: r.condition, value: r.value, match: r.match, search: r.search, threshold: r.threshold, margin: r.margin, forSeconds: r.forSeconds, missing: r.missing });
  const [asked, setAsked] = useState(key);
  useEffect(() => {
    const x = setTimeout(() => setAsked(key), 400);
    return () => clearTimeout(x);
  }, [key]);
  const input = JSON.parse(asked) as OwnIn;
  const out = useWish<Preview>('alerts.own.preview', input, { keep: true, enabled: known && input.value === r.value });
  if (out.fault) return <FaultNotice fault={out.fault} />;
  const p = out.data;
  if (!known) return <p className="text-soft">{t(r.condition === 'log' ? 'own.noSearch' : 'own.noValue')}</p>;
  if (!p) return <p className="text-soft">{t('own.looking')}</p>;
  return (
    <section aria-label={t('own.past')} className="rounded-md bg-sunken p-3">
      {p.curve.length > 1 && <Graph label={t('own.past')} height={140} value={(v) => amount(unit && r.condition !== 'unusual' ? unit : '', v)} threshold={p.limit === undefined ? undefined : { value: p.limit, label: t('detail.limit') }} series={[{ id: 'past', name: t('own.value'), points: p.curve }]} />}
      <p role="status" className="mt-2 font-semibold">{p.times ? t('own.would', { count: p.times, since: format.date(p.since) }) : t('own.wouldNot', { since: format.dateTime(p.since) })} {p.totalMs > 0 && t('own.together', { time: format.duration(p.totalMs) })}</p>
      {p.now !== undefined && r.condition !== 'unusual' && <p>{t('own.now', { value: amount(unit, p.now) })}</p>}
      {p.gaps && <p className="text-soft">{t('own.gaps')}</p>}
      {p.notice && p.better !== undefined && <p className="text-soft">{t('own.better', { value: amount(unit, p.better) })}</p>}
    </section>
  );
}

/** Earlier forms of a rule, to bring one back. */
export function Versions({ id, name, onClose }: { id: string; name: string; onClose: () => void }) {
  const t = useT('alr');
  const list = useWish<(Rule & { removed: boolean })[]>('alerts.own.versions', { id });
  const back = useAction<{ id: string; version: number }>('alerts.own.restore', { invalidate: ['alerts.rules', 'alerts.own.versions'], done: () => t('own.restored', { name }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('own.versions', { name })} footer={<Button onClick={onClose}>{t('detail.done')}</Button>}>
      <View state={list} skeleton="text">
        {(l) => (
          <List label={t('own.versions', { name })} items={l} itemKey={(v) => String(v.version)}
            render={(v) => (
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="min-w-0 flex-1 basis-48">{t('own.version', { number: v.version, time: format.dateTime(v.at), name: v.by })}<span className="block text-soft">{v.removed ? t('own.wasRemoved') : sentence(t, v)}</span></span>
                {v !== l[0] && !v.removed && <Button small busy={back.busy} onClick={() => back.run({ id, version: v.version })}>{t('own.restore', { number: v.version })}</Button>}
              </div>
            )} />
        )}
      </View>
    </Dialog>
  );
}

/** The condition in words. */
export function sentence(t: ReturnType<typeof useT>, o: Rule): string {
  const time = o.forSeconds ? t('own.during', { time: format.duration(o.forSeconds * 1000) }) : '';
  if (o.condition === 'log') return t('own.say.log', { count: o.threshold, time: format.duration(o.forSeconds * 1000), text: o.search?.text || t(`own.levels.${levelOf(o.search)}`) });
  return t(`own.say.${o.condition}`, { title: o.title, limit: amount(o.condition === 'unusual' ? 'percent' : o.unit, o.threshold), time }).trim();
}

export function useTest() {
  const t = useT('alr');
  const test = useAction<{ id: string }>('alerts.own.test', { done: () => t('own.tested') });
  return { icon: Send, label: t('own.test'), run: (id: string) => test.run({ id }) };
}
