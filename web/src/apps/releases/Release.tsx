import { useMemo, useState, type ReactNode } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, Dialog, Field, Form, Notice, Segmented, State, TextArea, TextInput, Time, View } from '@/ui';
import type { App, Changes, CommitInfo, Env, Point, Preview, Run, Version, Versions } from './types.ts';
import { DatabaseSteps } from './DatabaseSteps.tsx';
import { EnvMark, events, firstEnv, frozenWhy, has, nameOf, openVariables, reads, ReleaseFault, short, titleOf, refusals, useParams } from './work.tsx';

/** Commits as text: messages come from outside. */
export function CommitList({ list, total, label }: { list: CommitInfo[]; total?: number; label: string }) {
  const t = useT('dep');
  const [all, setAll] = useState(false);
  const shown = all ? list : list.slice(0, 6);
  return (
    <div>
      <ul aria-label={label} className="flex flex-col gap-1">
        {shown.map((c) => <li key={c.id} className="[overflow-wrap:anywhere]"><span className="font-mono text-small text-soft">{short(c.id)}</span> {display(c.subject)} <span className="text-small text-soft">{display(c.author)}, <Time at={c.at} /></span></li>)}
      </ul>
      {list.length > shown.length && <Button small variant="quiet" onClick={() => setAll(true)}>{t('commits.all', { count: list.length })}</Button>}
      {all && (total ?? 0) > list.length && <p className="text-small text-soft">{t('commits.more', { count: total! - list.length })}</p>}
    </div>
  );
}

export const pointWord = (t: T, p: Pick<Point, 'id'>) => (t.has(`point.${p.id}`) ? t(`point.${p.id}`) : display(p.id));

/** Everything that has to be read first; `more` is what the server has refused already. */
const warningsOf = (p: Preview, more: string[]) => [...new Set([...(p.variables.missing.length ? ['variables'] : []), ...(p.room.diskMB > 0 && p.room.diskMB < p.room.needDiskMB ? ['disk'] : []), ...p.warnings, ...more])];
/** The other warnings are only for people; the server does not refuse because of them. */
const known = new Set(Object.values(refusals));

type From = 'commit' | 'tag' | 'release' | 'image' | 'other';
interface StartIn { app: string; name: string; env: string; version: Version; anyway?: string[]; reason?: string; short?: boolean; group?: boolean }
interface PromoteIn { app: string; name: string; from: string; to: string; anyway?: string[] }

/** Releases a chosen version, or with `from` the very bytes that were tested there. */
export function ReleaseDialog({ app, env: asked, from, onClose }: { app: App; env?: string; from?: string; onClose: () => void }) {
  const t = useT('dep');
  const { p, go } = useParams();
  const source = app.envs.find((e) => e.name === from && e.live);
  const targets = app.envs.filter((e) => e !== source);
  const [envName, setEnv] = useState(() => (source ? (targets.find((e) => e.name === asked) ?? targets.find((e) => e.values === 'production') ?? targets[0]) : firstEnv(app, asked))?.name ?? '');
  const env = app.envs.find((e) => e.name === envName);
  const versions = useWish<Versions>('releases.versions', { app: app.id }, { enabled: !source });
  const kinds: From[] = app.plan.method === 'image' ? ['image', 'release'] : ['commit', 'tag', 'release', 'other'];
  const [kind, setKind] = useState<From>(kinds[0]!);
  const [picked, setPicked] = useState<Partial<Record<From, string>>>({ image: app.plan.image });
  const v = versions.data;
  const lists = useMemo((): Partial<Record<From, { value: string; label: string; hint: string }[]>> => ({
    commit: v?.commits.map((c) => ({ value: c.id, label: display(c.subject), hint: t('commits.hint', { id: short(c.id), author: display(c.author), time: format.ago(c.at) }) })),
    tag: v?.refs.filter((r) => r.tag).map((r) => ({ value: r.name, label: display(r.name), hint: short(r.commit) })),
    release: v?.releases.filter((r) => r.state !== 'removed').map((r) => ({ value: r.id, label: titleOf(r), hint: t('release.stored', { time: format.ago(r.createdAt) }) })),
  }), [v, t]);
  const value = (picked[kind] ?? lists[kind]?.[0]?.value ?? '').trim();
  const version: Version | null = source ? { kind: 'release', value: source.live!.id } : !value ? null : { kind: kind === 'other' ? (/^[0-9a-f]{7,64}$/.test(value) ? 'commit' : 'branch') : kind, value };
  const preview = useWish<Preview>('releases.preview', { app: app.id, env: envName, version }, { enabled: !!version && !!env, on: events });
  const pre = preview.data;
  const [read, setRead] = useState<ReadonlySet<string>>(new Set());
  const [reason, setReason] = useState('');
  const [group, setGroup] = useState(false);
  const label = env ? display(env.label) : '';
  const words = () => ({ title: t('release.ask', { app: app.name, env: label }), body: t(env?.live ? 'release.askBody' : 'release.askFirst', { env: label }), verb: t('release.verb', { env: label }), keep: t('release.keep') });
  const opts = { faults: 'inline' as const, invalidate: reads, ask: words, onDone: (o: { run: string | Run }) => go({ run: typeof o.run === 'string' ? o.run : o.run.id }) };
  const start = useAction<StartIn, { run: string | Run }>('releases.start', opts);
  const promote = useAction<PromoteIn, { run: string | Run }>('releases.promote', opts);
  const thaw = useAction<{ app: string; env: string; frozen: false }>('apps.triggers.pause', { invalidate: reads, done: () => t('freeze.ended') });
  const fault = start.fault ?? promote.fault;
  const refused = [p.anyway, refusals[fault?.code ?? '']].filter((w): w is string => !!w && known.has(w));
  const warnings = pre ? warningsOf(pre, refused) : [];
  const open = warnings.filter((w) => !read.has(w));
  const send = (brief?: boolean) => {
    if (!version || !env) return;
    const anyway = warnings.filter((w) => read.has(w) && known.has(w));
    const more = anyway.length ? { anyway } : {};
    if (source) void promote.run({ app: app.id, name: app.name, from: source.name, to: env.name, ...more });
    else void start.run({ app: app.id, name: app.name, env: env.name, version, ...more, ...(reason.trim() && { reason: reason.trim() }), ...(brief && { short: true }), ...(group && { group: true }) });
  };
  const list = lists[kind];
  const why = !version ? t('release.noVersion') : pre?.running && ['waiting', 'running'].includes(pre.running.state) ? t('release.running') : open.length ? t('release.tickFirst') : undefined;
  return (
    <Dialog open sticky size="large" onClose={onClose} title={source ? t('promote.title', { app: display(app.name) }) : t('release.title', { app: display(app.name) })} description={source ? t('promote.body', { from: display(source.label) }) : undefined}>
      <Form submit={t('release.verb', { env: label })} busy={start.busy || promote.busy} disabledReason={why} onCancel={onClose} onSubmit={() => send()}>
        <Field label={t('release.where')} required>
          <Choice label={t('release.where')} value={envName} onChange={(x) => { setEnv(x); setRead(new Set()); }} options={targets.map((e) => ({ value: e.name, label: display(e.label), hint: `${t(`values.${e.values}`)} ${e.live ? t('release.now', { release: nameOf(e.live) }) : t('env.nothing')}` }))} />
        </Field>
        {source ? <p>{t('promote.what')} <strong className="[overflow-wrap:anywhere]">{titleOf(source.live)}</strong></p> : (
          <div className="flex flex-col gap-2">
            <Field label={t('release.version')} required><Segmented<From> label={t('release.version')} value={kind} onChange={(k) => { setKind(k); setRead(new Set()); }} options={kinds.map((x) => ({ value: x, label: t(`release.from.${x}`) }))} /></Field>
            {kind === 'other' || kind === 'image' ? (
              <Field label={t(`release.${kind}`)} hint={t(`release.${kind}Hint`)} required><TextInput mono value={picked[kind] ?? ''} onChange={(x) => setPicked({ ...picked, [kind]: x })} /></Field>
            ) : <View state={versions} skeleton="text" isEmpty={() => !list?.length} empty={{ title: t(`release.none.${kind}`) }}>{() => <Pick options={list!} value={value} label={t(`release.from.${kind}`)} onChange={(x) => { setPicked({ ...picked, [kind]: x }); setRead(new Set()); }} />}</View>}
          </div>
        )}
        {version && <View state={preview} skeleton="text">{(x) => env && <WhatChanges p={x} warnings={warnings} app={app} env={env} read={read} onRead={setRead} thaw={() => thaw.run({ app: app.id, env: env.name, frozen: false })} />}</View>}
        {!source && app.group && <Checkbox label={t('release.group', { group: display(app.group) })} hint={t('release.groupHint')} checked={group} onChange={setGroup} />}
        {!source && <Field label={t('release.reason')} hint={t('release.reasonHint')}><TextArea rows={2} value={reason} onChange={setReason} /></Field>}
        {fault && (
          <ReleaseFault fault={fault} app={app} env={envName} act={fault.code === 'DEP-04-E2' && can('apps.manage') ? { label: t('freeze.end'), run: () => thaw.run({ app: app.id, env: envName, frozen: false }) } : undefined}>
            {fault.code === 'DEP-07-E1' && !source && <div><p className="mb-2">{t('release.short')}</p><Button onClick={() => send(true)}>{t('release.shortGo')}</Button></div>}
          </ReleaseFault>
        )}
      </Form>
    </Dialog>
  );
}

/** The newest few, and the rest on demand. */
function Pick({ options, value, label, onChange }: { options: { value: string; label: string; hint: string }[]; value: string; label: string; onChange: (v: string) => void }) {
  const t = useT('dep');
  const [n, setN] = useState(4);
  const shown = options.filter((o, i) => i < n || o.value === value);
  return <div className="flex flex-col gap-2"><Choice label={label} value={value} onChange={onChange} options={shown} />{options.length > n && <div><Button small variant="quiet" onClick={() => setN(n + 20)}>{t('release.older')}</Button></div>}</div>;
}

const Part = ({ title, children }: { title: string; children: ReactNode }) => <section className="border-t border-line pt-3"><h3 className="mb-1 font-semibold">{title}</h3>{children}</section>;

function WhatChanges({ p, warnings, app, env, read, onRead, thaw }: { p: Preview; warnings: string[]; app: App; env: Env; read: ReadonlySet<string>; onRead: (r: ReadonlySet<string>) => void; thaw: () => void }) {
  const t = useT('dep');
  const { go } = useParams();
  const c = p.commits;
  const openPoints = p.points.filter((x) => x.state !== 'ok');
  const { missing, changed, shared } = p.variables;
  const db: Changes = p.database;
  return (
    <div className="flex flex-col gap-3" aria-live="off">
      {p.running && <Notice tone="warning" title={t('release.busy', { person: display(p.running.person ?? '') || t('run.origin.push') })} action={{ label: t('fault.watch'), run: () => go({ run: p.running!.id }) }} />}
      {p.frozen && <Notice tone="warning" title={t('freeze.title')} action={can('apps.manage') ? { label: t('freeze.end'), run: thaw } : undefined}>{frozenWhy(t, p.frozen.why)}</Notice>}
      <Part title={t('changes.title', { env: display(env.label) })}>
        {c.back && <Notice tone="warning" title={t('changes.older')}>{t('changes.olderBody')}</Notice>}
        {c.jump && <Notice>{t('changes.jump')}</Notice>}
        {c.gone && <Notice>{t('changes.gone')}</Notice>}
        {c.commits.length ? <><p className="mb-1 text-soft">{t(c.back ? 'changes.undone' : 'changes.commits', { count: c.total })}</p><CommitList list={c.commits} total={c.total} label={t('changes.list')} /></> : !c.gone && <p>{t(env.live ? 'changes.none' : 'changes.first')}</p>}
        {p.built && <p className="mt-1"><State tone="success">{t('changes.built')}</State></p>}
        {p.plan.length > 0 && <p className="mt-1">{t('changes.plan', { list: format.list(p.plan.map((x) => (t.has(`plan.field.${x}`) ? t(`plan.field.${x}`) : display(x)))) })}</p>}
      </Part>
      {(missing.length > 0 || changed.length > 0 || shared.length > 0) && (
        <Part title={t('variables.title')}>
          {missing.map((m) => <p key={m.name}><State tone="danger">{m.in.length ? t('variables.missing', { name: display(m.name), in: format.list(m.in.map((x) => display(app.envs.find((e) => e.name === x)?.label ?? x))), env: display(env.label) }) : t('variables.missingAll', { name: display(m.name) })}</State></p>)}
          {changed.length > 0 && <p>{t('variables.changed', { list: format.list(changed.map(display)) })}</p>}
          {shared.length > 0 && <p className="text-danger">{t('variables.shared', { list: format.list(shared.map(display)) })}</p>}
          {missing.length > 0 && has('projects') && <div className="mt-2"><Button small onClick={() => openVariables(app)}>{t('variables.open')}</Button></div>}
        </Part>
      )}
      {(db.new.length > 0 || db.gone.length > 0) && (
        <Part title={t('database.steps')}>
          {db.new.length > 0 && <><p className="mb-1">{t(app.database ? 'database.new' : 'database.notRun', { count: db.new.length })} {app.database && t(app.database.copy ? 'database.copied' : 'database.uncopied')}</p><DatabaseSteps list={db.new} label={t('database.steps')} /></>}
          {db.gone.length > 0 && <p className="mt-2">{t('database.gone', { count: db.gone.length })}</p>}
        </Part>
      )}
      {openPoints.length > 0 && <Part title={t('ready.open')}><ul>{openPoints.map((x) => <li key={x.id}><State tone={x.required ? 'danger' : 'warning'}>{pointWord(t, x)}</State>{x.required && <Badge tone="danger">{t('ready.needed')}</Badge>}</li>)}</ul></Part>}
      {warnings.length > 0 && (
        <Part title={t('warn.title')}>
          {warnings.map((w) => <Checkbox key={w} label={t.has(`warn.${w}`) ? t(`warn.${w}`) : display(w)} checked={read.has(w)} onChange={(on) => { const n = new Set(read); if (on) n.add(w); else n.delete(w); onRead(n); }} />)}
        </Part>
      )}
      <p className="flex items-center gap-2 text-soft">{t('release.goesTo')} <EnvMark env={env} /></p>
    </div>
  );
}
