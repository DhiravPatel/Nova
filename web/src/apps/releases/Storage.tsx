import { Star, StarOff } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Field, Form, IconButton, JobProgress, KeyValue, Meter, Notice, NumberInput, Section, Time, View } from '@/ui';
import { StopDialog, VisitorFields, type Visitors } from './Application.tsx';
import { within } from './Plan.tsx';
import { useEdit } from './Settings.tsx';
import type { App, CleanPlan, EndPlan, Env, Named, Release, Versions } from './types.ts';
import { events, leaving, reads, ReleaseFault, servesIn, titleOf } from './work.tsx';

const size = (v: number) => format.bytes(v);

/** What the stored releases take, and what may go (DEP-22). */
export function Storage({ app }: { app: App }) {
  const t = useT('dep');
  const may = can('apps.manage');
  const [keep, setKeep] = useState(app.keep);
  const [sel, setSel] = useState<ReadonlySet<string>>(new Set());
  const [store, setStore] = useState(false);
  const save = useEdit(app, t('storage.saved'));
  const plan = useWish<CleanPlan>('releases.clean.plan', { app: app.id }, { enabled: may, on: events });
  const versions = useWish<Versions>('releases.versions', { app: app.id }, { on: events });
  const star = useAction<{ release: string; star: boolean }>('releases.star', { invalidate: reads, done: (_, i) => t(i.star ? 'storage.starred' : 'storage.unstarred'), undo: (_, i) => ({ action: 'releases.star', input: { ...i, star: !i.star } }) });
  const clean = useRun<{ app: string; releases: string[]; store?: boolean }>('releases.clean', () => { setSel(new Set()); setStore(false); plan.retry(); versions.retry(); });
  const stored = versions.data?.releases.filter((r) => r.state !== 'removed') ?? [];
  const role = (r: Release): string => { const l = servesIn(app, r); if (l.length) return t('storage.live', { list: format.list(l.map((e) => display(e.label))) }); return app.envs.some((e) => e.standby?.id === r.id) ? t('storage.standby') : ''; };
  return (
    <>
      <Section title={t('storage.title')} description={t('storage.body')}>
        {may ? (
          <Form submit={t('storage.save')} busy={save.busy} fault={save.fault} onSubmit={() => save.run({ app: app.id, keep })}>
            <Field label={t('storage.working')} hint={t('storage.workingHint')} required check={() => within(t('checks.range', { from: 3, to: 50 }), keep.working, 3, 50)}><NumberInput value={keep.working || null} onChange={(v) => setKeep({ ...keep, working: v ?? 0 })} min={3} max={50} /></Field>
            <Field label={t('storage.failed')} hint={t('storage.failedHint')} required check={() => within(t('checks.range', { from: 0, to: 10 }), keep.failed, 0, 10)}><NumberInput value={keep.failed < 0 ? null : keep.failed} onChange={(v) => setKeep({ ...keep, failed: v ?? -1 })} min={0} max={10} /></Field>
          </Form>
        ) : <KeyValue items={[{ label: t('storage.working'), value: app.keep.working }, { label: t('storage.failed'), value: app.keep.failed }]} />}
      </Section>
      <Section title={t('storage.stored')} description={t('storage.starHint')}>
        <View state={versions} isEmpty={() => !stored.length} empty={{ title: t('release.none.release') }}>
          {() => (
            <ul aria-label={t('storage.stored')} className="divide-y divide-line rounded-md border border-line">
              {stored.map((r) => (
                <li key={r.id} className="flex items-center gap-2 px-3 py-2">
                  <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{titleOf(r)} <span className="text-small text-soft">{size(r.size)}, <Time at={r.createdAt} /></span>{role(r) && <> <Badge tone="success">{role(r)}</Badge></>}{!r.worked && <> <Badge>{t('storage.untested')}</Badge></>}</span>
                  {may ? <IconButton icon={r.star ? StarOff : Star} pressed={r.star} label={t(r.star ? 'storage.unstar' : 'storage.star', { release: titleOf(r) })} onClick={() => star.run({ release: r.id, star: !r.star })} /> : r.star && <Badge>{t('storage.protected')}</Badge>}
                </li>
              ))}
            </ul>
          )}
        </View>
      </Section>
      {may && (
        <Section title={t('clean.title')} description={t('clean.body')}>
          <View state={plan} skeleton="text">
            {(d) => {
              const frees = d.removable.filter((x) => sel.has(x.release.id)).reduce((n, x) => n + x.frees, 0) + (store ? d.usage.store : 0);
              return (
                <div className="flex flex-col gap-3">
                  <Meter label={t('clean.used')} value={d.usage.total} max={d.usage.total + d.usage.free} text={t('clean.of', { used: size(d.usage.total), free: size(d.usage.free) })} />
                  {d.room.diskMB < d.room.needDiskMB * 2 && <Notice tone="warning" title={t('clean.tight')}>{t('clean.tightBody')}</Notice>}
                  <div>
                    {d.removable.map((x) => <Checkbox key={x.release.id} label={titleOf(x.release)} hint={t('clean.frees', { size: size(x.frees) })} checked={sel.has(x.release.id)} onChange={(on) => { const n = new Set(sel); if (on) n.add(x.release.id); else n.delete(x.release.id); setSel(n); }} />)}
                    {!d.removable.length && <p>{t('clean.nothing')}</p>}
                    {d.usage.store > 0 && <Checkbox label={t('clean.store')} hint={t('clean.storeHint', { size: size(d.usage.store) })} checked={store} onChange={setStore} />}
                  </div>
                  {clean.job && <JobProgress job={clean.job} />}
                  {clean.fault && <ReleaseFault fault={clean.fault} app={app} act={clean.fault.code === 'DEP-GUARDED' ? { label: t('clean.again'), run: () => { setSel(new Set()); plan.retry(); } } : undefined} />}
                  <div><Button busy={clean.busy} disabledReason={sel.size || store ? undefined : t('clean.choose')} onClick={() => clean.go({ app: app.id, releases: [...sel], ...(store && { store: true }) })}>{sel.size || store ? t('clean.go', { size: size(frees) }) : t('clean.verb')}</Button></div>
                </div>
              );
            }}
          </View>
        </Section>
      )}
    </>
  );
}

interface DeleteIn { app: string; name: string; backup: boolean; visitors: Visitors; to?: string; addresses: boolean; secrets: boolean; kept: boolean; anyway?: boolean }
interface DeleteOut { removed: unknown[]; stayed: unknown[]; copy?: string }

/** The end of an application needs a plan as well (DEP-23). */
export function EndPart({ app }: { app: App }) {
  const t = useT('dep');
  const [stop, setStop] = useState<Env>();
  const [remove, setRemove] = useState(false);
  const running = app.envs.filter((e) => e.live && !e.stopped);
  if (!can('apps.delete')) return <Notice>{t('settings.mayNot')}</Notice>;
  return (
    <>
      <Section title={t('end.stop')} description={t('end.stopBody')}>
        {running.length ? <div className="flex flex-wrap gap-2">{running.map((e) => <Button key={e.name} onClick={() => setStop(e)}>{t('stop.verb', { env: display(e.label) })}</Button>)}</div> : <p>{t('end.nothingRuns')}</p>}
      </Section>
      <Section title={t('end.delete')} description={t('end.deleteBody')}><Button variant="danger" onClick={() => setRemove(true)}>{t('end.open')}</Button></Section>
      {stop && <StopDialog app={app} env={stop} onClose={() => setStop(undefined)} />}
      {remove && <DeleteDialog app={app} onClose={() => setRemove(false)} />}
    </>
  );
}

const Left = ({ title, list, none }: { title: string; list: string[]; none: string }) => <li><strong>{title}</strong>: {list.length ? <span className="[overflow-wrap:anywhere]">{format.list(list)}</span> : <span className="text-soft">{none}</span>}</li>;
function DeleteDialog({ app, onClose }: { app: App; onClose: () => void }) {
  const t = useT('dep');
  const plan = useWish<EndPlan>('apps.end.plan', { app: app.id });
  const [v, setV] = useState({ backup: true, visitors: 'notice' as Visitors, to: '', addresses: false, secrets: false, kept: false });
  const put = (more: Partial<typeof v>) => setV({ ...v, ...more });
  const d = plan.data;
  const kept = d ? Object.values(d.kept.kept).reduce((a, b) => a + b, 0) : 0;
  const names = (l: Named[]) => l.map((x) => display(x.name));
  const run = useRun<DeleteIn, DeleteOut>('apps.delete', undefined, () => ({
    title: t('end.ask', { app: app.name }), body: t('end.askBody'), verb: t('end.verb', { app: app.name }), keep: t('end.keep'),
    losses: [{ name: t('end.releases', { count: d?.releases ?? 0 }), size: size(d?.kept.total ?? 0) }, ...(v.kept && kept ? [{ name: t('end.keptData'), size: size(kept), ...(v.backup && { copy: t('end.copyBefore') }) }] : []), ...(v.secrets ? names(d?.secrets ?? []).map((name) => ({ name })) : [])],
  }));
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('end.title', { app: display(app.name) })} description={t('end.titleBody')}>
      <View state={plan} skeleton="text">
        {(x) => (
          <Form danger submit={t('end.next')} cancel={t('end.keep')} busy={run.busy} onCancel={onClose} onSubmit={() => { leaving.add(app.id); return run.go({ app: app.id, name: app.name, backup: v.backup, visitors: v.visitors, addresses: v.addresses, secrets: v.secrets, kept: v.kept, ...(v.visitors === 'redirect' && { to: v.to.trim() }), ...(x.callers.length > 0 && { anyway: true }) }); }}>
            {x.callers.length > 0 && <Notice tone="danger" title={t('end.callers', { count: x.callers.length, list: format.list(names(x.callers)) })}>{t('end.callersBody')}</Notice>}
            <ul className="flex flex-col gap-1">
              <Left title={t('end.addresses')} list={names(x.addresses)} none={t('end.none')} />
              <Left title={t('end.triggers')} list={x.triggers.map((y) => `${display(y.where)} (${display(app.envs.find((e) => e.name === y.env)?.label ?? y.env)})`)} none={t('end.none')} />
              <Left title={t('end.secrets')} list={names(x.secrets)} none={t('end.none')} />
              <Left title={t('end.databases')} list={names(x.databases)} none={t('end.none')} />
            </ul>
            <p>{t('end.triggersGo')} {x.databases.length > 0 && t('end.databasesStay')}</p>
            <Checkbox label={t('end.backup')} hint={t('end.backupHint')} checked={v.backup} onChange={(backup) => put({ backup })} />
            {x.addresses.length > 0 && <Checkbox label={t('end.freeAddresses')} hint={t('end.freeAddressesHint')} checked={v.addresses} onChange={(addresses) => put({ addresses })} />}
            {x.secrets.length > 0 && <Checkbox label={t('end.freeSecrets')} hint={t('end.freeSecretsHint')} checked={v.secrets} onChange={(secrets) => put({ secrets })} />}
            {kept > 0 && <Checkbox label={t('end.freeKept', { size: size(kept) })} hint={t('end.freeKeptHint')} checked={v.kept} onChange={(y) => put({ kept: y })} />}
            {!v.addresses && x.addresses.length > 0 && <VisitorFields value={v.visitors} to={v.to} onChange={(visitors, to) => put({ visitors, to })} />}
            {run.job && <JobProgress job={run.job} />}
            {run.fault && <ReleaseFault fault={run.fault} app={app} />}
          </Form>
        )}
      </View>
    </Dialog>
  );
}
