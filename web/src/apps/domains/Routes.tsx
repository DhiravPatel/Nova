import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, useAction, useWish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { TestConnection } from '@/shared/network';
import { Badge, Button, Checkbox, Code, CodeBlock, Dialog, Disclosure, FaultNotice, Field, Form, IconButton, KeyValue, Notice, Section, TextInput } from '@/ui';
import { firstTarget, useTargets } from './Target.tsx';
import type { Address, Problem, Route, RoutesLook } from './types.ts';
import { allWays, draftsOf, plainWays, RouteTarget, WaysFields, WaysList, weightOk, type Draft } from './Ways.tsx';
import { back, live, pathProblem, reachOf, reads, tidyPath, useCalm } from './work.tsx';

/** As the server takes it: how a target is seen is its own answer. */
const plain = (r: Route) => ({ id: r.id, path: r.path, strip: r.strip, ...plainWays(allWays(r)) });
interface SetIn { id: string; name: string; routes: ReturnType<typeof plain>[]; anyway?: boolean }
/** Without an answer of the server: the longest beginning first. */
const byLength = (l: Route[]) => l.toSorted((a, b) => b.path.length - a.path.length);
const inOrder = (l: Route[], order: string[] | undefined) => (order ? l.toSorted((a, b) => order.indexOf(a.id) - order.indexOf(b.id)) : byLength(l));

function useSetRoutes(a: Address, done: (t: T) => string, onDone?: () => void) {
  const t = useT('dom');
  return useAction<SetIn, { address: Address; tookMs: number }>('domains.routes.set', {
    faults: 'inline', invalidate: reads, onDone, done: () => done(t),
    undo: () => back('domains.routes.set', { id: a.id, name: a.name, routes: a.routes.map(plain), anyway: true }, a.name),
    ask: () => ({ title: t('routes.ask', { name: a.shown }), body: t('routes.askBody'), verb: t('routes.save'), keep: t('routes.keep') }),
  });
}

/** Which path leads where, in the order in which the entrance tries them (DOM-02). */
export function RoutesPage({ a }: { a: Address }) {
  const t = useT('dom');
  const may = can('domains.manage');
  const look = useWish<RoutesLook>('domains.routes.look', { id: a.id, routes: a.routes.map(plain) }, { enabled: may, on: live, keep: true });
  const [edit, setEdit] = useState<Route | 'new'>();
  const remove = useSetRoutes(a, (x) => x('routes.removed'));
  const list = inOrder(a.routes, look.data?.order);
  return (
    <div className="max-w-4xl">
      <Section title={t('part.routes')} description={t('routes.body')} actions={may && <Button icon={Plus} onClick={() => setEdit('new')}>{t('routes.add')}</Button>}>
        <div className="flex flex-col gap-3">
          {look.data?.problems.map((p, i) => <Contradiction key={i} p={p} routes={list} />)}
          {remove.fault && <RouteFault fault={remove.fault} routes={list} />}
          <ol aria-label={t('routes.order')} className="flex flex-col gap-2">
            {list.map((r, i) => (
              <li key={r.id} className="flex flex-wrap items-start justify-end gap-x-3 gap-y-1 rounded-md border border-line bg-raised p-3">
                <span className="w-5 shrink-0 text-end text-soft tabular-nums">{i + 1}</span>
                <div className="min-w-0 flex-1 basis-48">
                  <p className="flex flex-wrap items-center gap-2"><span className="font-mono font-semibold [overflow-wrap:anywhere]">{display(r.path)}</span>{r.path === '/' && <span className="text-soft">{t('routes.rest')}</span>}{r.strip && <Badge>{t('routes.strip')}</Badge>}</p>
                  <p><RouteTarget r={r} /></p>
                  {r.more.length > 0 && <Disclosure title={t('ways.all')}><WaysList r={r} /></Disclosure>}
                  {r.seen.shut && <Notice tone="warning" title={t('routes.shut')}>{t(r.seen.shut.why === 'missing' ? 'routes.shutMissing' : 'routes.shutBody', { where: display(r.seen.shut.where) })}</Notice>}
                  {allWays(r).filter((w) => w.seen.state === 'silent' && reachOf(w.seen)).map((w, j) => <div key={j}><TestConnection target={reachOf(w.seen)} /></div>)}
                  {r.seen.state === 'silent' && r.target.kind === 'port' && r.seen.projectName && <p className="text-small text-soft">{t('routes.reserved', { project: display(r.seen.projectName) })}</p>}
                </div>
                {may && <span className="flex shrink-0 gap-1"><IconButton icon={Pencil} label={t('routes.edit', { path: r.path })} onClick={() => setEdit(r)} />
                  <IconButton icon={Trash2} label={t('routes.remove', { path: r.path })} disabledReason={a.routes.length === 1 ? t('routes.last') : undefined} onClick={() => remove.run({ id: a.id, name: a.name, routes: a.routes.filter((x) => x.id !== r.id).map(plain) })} /></span>}
              </li>
            ))}
          </ol>
        </div>
      </Section>
      {may && <Try a={a} />}
      <Section title={t('routes.passed')} description={t('routes.passedBody')}>
        <Disclosure title={t('routes.circle')}>
          <p className="mb-2">{t('routes.circleBody')}</p>
          <KeyValue items={(['express', 'django', 'laravel', 'rails', 'next', 'wordpress'] as const).map((k) => ({ label: t(`framework.${k}`), value: <Code>{t(`framework.${k}Set`)}</Code> }))} />
        </Disclosure>
        <Disclosure title={t('routes.lasting')}><p>{t('routes.lastingBody')}</p></Disclosure>
      </Section>
      {edit && <RouteDialog a={a} route={edit === 'new' ? undefined : edit} onClose={() => setEdit(undefined)} />}
    </div>
  );
}

const pathsOf = (ids: string[], routes: Pick<Route, 'id' | 'path'>[]) => ids.map((id) => routes.find((r) => r.id === id)?.path ?? id).map(display);
/** Two rules for the same addresses: the first in the order wins, and the other one is never asked. */
function Contradiction({ p, routes }: { p: Problem; routes: Pick<Route, 'id' | 'path'>[] }) {
  const t = useT('dom');
  const paths = pathsOf(p.ids, routes);
  return <Notice tone="warning" title={p.message}>{paths.length > 0 && <p className="font-mono">{paths.join(', ')}</p>}{p.code === 'DOM-02-E2' && paths[0] && <p>{t('routes.wins', { path: paths[0] })}</p>}</Notice>;
}

function RouteFault({ fault: f, routes, anyway }: { fault: Fault; routes: Pick<Route, 'id' | 'path'>[]; anyway?: () => void }) {
  const t = useT('dom');
  const project = f.data?.['name'] ?? f.data?.['project'];
  const wins = String(f.data?.['wins'] ?? '');
  return (
    <div className="flex flex-col gap-2">
      <FaultNotice fault={f} />
      {typeof project === 'string' && project && <p>{t('routes.reserved', { project: display(project) })}</p>}
      {f.code === 'DOM-02-E2' && wins && <p>{t('routes.wins', { path: pathsOf([wins], routes)[0]! })}</p>}
      {f.code === 'DOM-02-E1' && anyway && <div><Button onClick={anyway}>{t('routes.anyway')}</Button></div>}
    </div>
  );
}

function RouteDialog({ a, route, onClose }: { a: Address; route?: Route; onClose: () => void }) {
  const t = useT('dom');
  const targets = useTargets();
  const [path, setPath] = useState(route?.path ?? '');
  const [strip, setStrip] = useState(route?.strip ?? false);
  const [chosen, setWays] = useState<Draft[] | undefined>(route && draftsOf(route));
  const ways = chosen ?? [{ key: 0, weight: 1, target: targets.data ? firstTarget(targets.data, { project: a.project || undefined }) : { kind: 'app' as const } }];
  const target = ways[0]!.target;
  const clean = tidyPath(path) || '/';
  const pattern = clean.includes('*');
  const problem = path.trim() ? pathProblem(clean) : null;
  const id = route?.id ?? 'new';
  const next = [...a.routes.filter((r) => r.id !== id).map(plain), { id, path: clean, strip: strip && !pattern && clean !== '/', ...plainWays(ways) }];
  const text = problem || !path.trim() || ways.length > 1 && !ways.every((w) => weightOk(w.weight)) ? '' : JSON.stringify(next);
  const calm = useCalm(text);
  const look = useWish<RoutesLook>('domains.routes.look', { id: a.id, routes: calm ? JSON.parse(calm) as unknown : [] }, { enabled: !!calm && calm === text });
  // What was said about an earlier text does not count for this one.
  const problems = calm === text ? look.data?.problems ?? [] : [];
  const save = useSetRoutes(a, (x) => x('routes.saved', { path: clean }), onClose);
  const send = (anyway?: boolean) => save.run({ id: a.id, name: a.name, routes: next, ...(anyway && { anyway: true }) });
  const base = clean.replace(/\/$/, '');
  return (
    <Dialog open sticky onClose={onClose} title={route ? t('routes.edit', { path: route.path }) : t('routes.add')}>
      <Form submit={t('routes.save')} busy={save.busy} onCancel={onClose} onSubmit={() => send()}>
        <Field label={t('routes.path')} required hint={t('routes.pathHint')} check={() => (problem ? t(problem) : null)}><TextInput mono autoFocus={!route} value={path} onChange={setPath} maxLength={500} /></Field>
        <WaysFields value={ways} onChange={setWays} />
        {!pattern && clean !== '/' && !problem && ['app', 'container', 'port', 'folder'].includes(target.kind) && (
          <div className="flex flex-col gap-2">
            <Checkbox label={t('routes.stripLabel')} hint={t('routes.stripHint')} checked={strip} onChange={setStrip} />
            <p role="status" className="rounded-md bg-sunken p-2">{t.rich('routes.example', { outside: `${base}/start`, inside: strip ? '/start' : `${base}/start` }, { b: (c) => <span className="font-mono [overflow-wrap:anywhere]">{c}</span> })}</p>
          </div>
        )}
        {problems.map((p, i) => <Contradiction key={i} p={p} routes={next} />)}
        {save.fault && <RouteFault fault={save.fault} routes={next} anyway={() => void send(true)} />}
      </Form>
    </Dialog>
  );
}

/** Which rule answers an address, and what the application gets to see. */
function Try({ a }: { a: Address }) {
  const t = useT('dom');
  const [text, setText] = useState('');
  const [url, setUrl] = useState('');
  const state = useWish<RoutesLook>('domains.routes.look', { id: a.id, routes: a.routes.map(plain), url }, { enabled: !!url });
  const x = state.data?.answer;
  return (
    <Section title={t('try.title')} description={t('try.body')}>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); const s = text.trim(); if (s) setUrl(/^https?:\/\//i.test(s) ? s : `https://${a.name}${s.startsWith('/') ? '' : '/'}${s}`); }}>
        <div className="min-w-0 flex-1 basis-60"><TextInput mono label={t('try.address')} value={text} onChange={setText} autoComplete="off" /></div>
        <Button submit busy={state.loading && !!url}>{t('try.verb')}</Button>
      </form>
      <div role="status" className="mt-3">
        {url && state.fault && <FaultNotice fault={state.fault} />}
        {url && state.data && !x && <Notice tone="warning" title={t('try.none')} />}
        {x && (
          <>
            <KeyValue items={[
              { label: t('try.rule'), value: <span className="font-mono">{display(x.rule)}</span> },
              { label: t('col.target'), value: display(x.target) },
              { label: t(['redirect', 'leads'].includes(x.kind) ? 'try.goes' : 'try.gets'), value: <span className="font-mono">{display(x.passed.url)}</span> },
            ]} />
            {Object.keys(x.passed.fields).length > 0 && <Disclosure title={t('try.fields')}><CodeBlock wrap label={t('try.fields')} text={Object.entries(x.passed.fields).map(([k, v]) => `${k}: ${v}`).join('\n')} /></Disclosure>}
          </>
        )}
      </div>
    </Section>
  );
}
