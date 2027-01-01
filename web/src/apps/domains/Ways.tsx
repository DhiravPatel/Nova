import { Plus, Trash2 } from 'lucide-react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Field, IconButton, NumberInput } from '@/ui';
import { cleanTarget, spreadable, TargetFields, useTargets } from './Target.tsx';
import type { Route, Seen, Target, Targets, Way } from './types.ts';
import { SeenMark, targetWords } from './work.tsx';

const waysMax = 10;
/** One target of a route while somebody edits it. `was` is what the server said about it. */
export interface Draft { key: number; target: Target; weight: number | null; was?: Way }

export const allWays = (r: Pick<Route, 'target' | 'weight' | 'seen' | 'more'>): Way[] => [{ target: r.target, weight: r.weight, seen: r.seen }, ...r.more];
export const draftsOf = (r: Route): Draft[] => allWays(r).map((was, key) => ({ key, target: was.target, weight: was.weight, was }));
/** As the server takes it. The weight of a single target means nothing. */
export function plainWays(l: { target: Target; weight: number | null }[]) {
  const [first, ...more] = l.map((w) => ({ target: cleanTarget(w.target), weight: l.length > 1 ? w.weight ?? 0 : 1 }));
  return { ...first!, more };
}
export const weightOk = (w: number | null) => w !== null && Number.isInteger(w) && w >= 1 && w <= 100;
/** A program of a project that this person may not see comes without its name, and goes back like that. */
export const hidden = (x: Target) => (x.kind === 'app' && !x.project) || (x.kind === 'release' && !x.app);
/** Shown as it is, with another one to choose: hidden targets, and what is left of a deleted application. */
const fixed = (x: Target) => hidden(x) || x.kind === 'closed' || x.kind === 'last';

const same = (a: Target, b: Target) => JSON.stringify(cleanTarget(a)) === JSON.stringify(cleanTarget(b));
/** Something that is not among the targets yet, from the same project if possible. */
export function another(d: Targets | undefined, l: Target[]): Target {
  const project = l[0]?.project;
  const apps = d?.apps.toSorted((a, b) => Number(b.project === project) - Number(a.project === project)) ?? [];
  const all: Target[] = [
    ...apps.map((a): Target => ({ kind: 'app', project: a.project, service: a.service })),
    ...(d?.containers ?? []).flatMap((c) => c.ports.slice(0, 1).map((port): Target => ({ kind: 'container', container: c.name, port }))),
    // The port of a project is the same place as its program.
    ...(d?.ports ?? []).filter((p) => !p.project).map((p): Target => ({ kind: 'port', port: p.port })),
  ];
  return all.find((x) => !l.some((y) => same(x, y))) ?? { kind: 'port' };
}

function seenNow(w: Draft, d: Targets | undefined): Seen {
  const x = w.target;
  if (w.was && same(w.was.target, x)) return w.was.seen;
  const app = x.kind === 'app' ? d?.apps.find((a) => a.project === x.project && a.service === x.service) : undefined;
  const state = app ? (app.running ? 'answers' : 'silent') : x.kind === 'port' && d && x.port ? (d.ports.some((p) => p.port === x.port) ? 'answers' : 'silent') : 'unknown';
  return { label: '', state };
}

/** One target, or several that share the requests by weight (DOM-02). */
export function WaysFields({ value: l, onChange }: { value: Draft[]; onChange: (l: Draft[]) => void }) {
  const t = useT('dom');
  const { data } = useTargets();
  const several = l.length > 1;
  const sum = l.reduce((n, w) => n + (weightOk(w.weight) ? w.weight! : 0), 0);
  const put = (key: number, more: Partial<Draft>) => onChange(l.map((w) => (w.key === key ? { ...w, ...more } : w)));
  const add = () => onChange([...l, { key: Math.max(...l.map((w) => w.key)) + 1, target: another(data, l.map((w) => w.target)), weight: 1 }]);
  const fields = (w: Draft) => (w.was && fixed(w.target)
    ? <div className="flex flex-wrap items-center gap-2"><span>{targetWords(t, w.target, w.was.seen)}</span><Button small onClick={() => put(w.key, { target: another(data, l.map((y) => y.target)) })}>{t('ways.choose')}</Button></div>
    : <TargetFields value={w.target} several={several} onChange={(target) => put(w.key, { target })} />);
  return (
    <div className="flex flex-col gap-4">
      {!several ? l.map((w) => <div key={w.key}>{fields(w)}</div>) : l.map((w, i) => (
        <div key={w.key} role="group" aria-label={t('ways.one', { number: i + 1 })} className="flex flex-col gap-4 rounded-md border border-line p-3">
          <div className="flex flex-wrap items-center gap-x-3"><h3 className="font-semibold">{t('ways.one', { number: i + 1 })}</h3><SeenMark seen={seenNow(w, data)} />
            <span className="ms-auto"><IconButton icon={Trash2} label={t('ways.remove', { number: i + 1 })} onClick={() => onChange(l.filter((y) => y.key !== w.key))} /></span></div>
          {fields(w)}
          <Field label={t('ways.weight')} required check={() => (w.weight === null || weightOk(w.weight) ? null : t('ways.weightWrong'))}
            hint={weightOk(w.weight) ? t('ways.share', { share: format.percent(w.weight! / sum) }) : undefined}>
            <NumberInput value={w.weight} onChange={(weight) => put(w.key, { weight })} min={1} max={100} />
          </Field>
        </div>
      ))}
      {several && <p className="text-soft">{t('ways.divided')}</p>}
      {l.length < waysMax && spreadable(l[0]!.target.kind) && <div><Button small variant="quiet" icon={Plus} onClick={add}>{t('ways.add')}</Button></div>}
    </div>
  );
}

/** "Application web of shop and 1 more", with how the server sees them all. */
export function RouteTarget({ r }: { r: Route }) {
  const t = useT('dom');
  const l = allWays(r);
  const silent = l.filter((w) => w.seen.state === 'silent').length;
  const mark = l.length > 1 && silent > 0 && silent < l.length ? 'some' : 'one';
  const seen = l.find((w) => w.seen.state === 'unknown')?.seen ?? r.seen;
  return (
    <span className="flex flex-wrap items-center gap-x-3 [overflow-wrap:anywhere]">{waysWords(t, r)} {r.target.kind !== 'redirect' && (mark === 'some' ? <span className="text-warning">{t('ways.silent', { count: silent, total: l.length })}</span> : <SeenMark seen={silent ? l.find((w) => w.seen.state === 'silent')!.seen : seen} />)}</span>
  );
}
export const waysWords = (t: ReturnType<typeof useT>, r: Route) => (r.more.length ? t('ways.more', { target: targetWords(t, r.target, r.seen), count: r.more.length }) : targetWords(t, r.target, r.seen));

/** Every target of a route with its share, for people who only look as well. */
export function WaysList({ r }: { r: Route }) {
  const t = useT('dom');
  const l = allWays(r);
  const sum = l.reduce((n, w) => n + w.weight, 0);
  return <ul aria-label={t('ways.all')} className="flex flex-col gap-1">{l.map((w, i) => <li key={i} className="flex flex-wrap items-center gap-x-3 [overflow-wrap:anywhere]"><span className="tabular-nums">{format.percent(w.weight / sum)}</span>{display(targetWords(t, w.target, w.seen))} <SeenMark seen={w.seen} /></li>)}</ul>;
}
