import { useCallback, useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, openApp, openObject, toFault, useAction, wish, type Job, type NovaFault } from '@/sdk';
import { Button, Checkbox, Choice, Dialog, DialogView, Disclosure, FaultNotice, Notice, PlainTable } from '@/ui';
import { Left } from './Result.tsx';
import { has, useShop } from './shop.tsx';
import type { Asked, Part, Preview } from './types.ts';

/** A preview is made freshly each time, because it is used up by one change. */
function usePreview(asked: Asked) {
  const [got, setGot] = useState<{ data: Preview | undefined; fault: NovaFault | null; loading: boolean }>({ data: undefined, fault: null, loading: true });
  const [round, setRound] = useState(0);
  useEffect(() => {
    const stop = new AbortController();
    setGot((g) => ({ data: g.data, fault: null, loading: true }));
    wish<Preview>('packages.preview', asked, { signal: stop.signal }).then(
      (data) => !stop.signal.aborted && setGot({ data, fault: null, loading: false }),
      (e) => { const f = toFault(e); if (!stop.signal.aborted && !isCancelled(f)) setGot({ data: undefined, fault: f, loading: false }); },
    );
    return () => stop.abort();
  }, [asked, round]);
  return { ...got, retry: useCallback(() => setRound((n) => n + 1), []) };
}

/** What a change would do, the choices for it, and the button that starts it. */
export function Plan({ first, automatic, onClose }: { first: Asked; automatic?: boolean; onClose: () => void }) {
  const t = useT('packages');
  const { stop } = useShop();
  const [asked, setAsked] = useState(first);
  const state = usePreview(asked);
  const [start, setStart] = useState(false);
  const [anyway, setAnyway] = useState(false);
  const [restore, setRestore] = useState<'none' | 'copies' | null>(null);
  const [settings, setSettings] = useState<'show' | 'mine' | 'new'>('show');
  const [keep, setKeep] = useState(false);
  const p = state.data;
  const names = p?.confirm ?? '';
  const change = asked.do === 'back' ? 'update' : asked.do;
  const act = useAction<Record<string, unknown>, Job>(automatic ? 'packages.automatic' : `packages.${change}`, {
    faults: 'inline', invalidate: 'packages.*',
    ask: () => ({
      title: t('plan.ask', { do: asked.do, names }), body: asked.do !== 'remove' && p?.remove.length ? t('plan.askRemoves', { names }) : t('plan.askBody', { do: asked.do }),
      verb: t('plan.verb', { do: asked.do, names }), keep: t('plan.keep'), danger: asked.do === 'remove' || !!p?.remove.length,
    }),
  });
  const go = async () => {
    const more = automatic ? {} : change === 'install' ? { start } : change === 'remove' ? { anyway } : { restore: restore ?? (p!.restore.copies ? 'copies' : 'none'), settings, keep };
    if (await act.run({ plan: p!.id, name: names, ...more })) onClose();
  };
  const full = p?.problem?.code === 'PKG-04-E3', needed = p?.problem?.code === 'PKG-02-E1';
  const why = stop ?? (state.loading ? t('plan.waiting') : !p ? t('plan.none') : full ? p.problem!.message : needed && !anyway ? t('plan.needed') : undefined);
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('plan.title', { do: asked.do, count: first.packages.length, name: first.packages[0]?.name ?? '' })} footer={
      <>
        <Button onClick={onClose}>{t('plan.close')}</Button>
        <Button variant={asked.do === 'remove' || p?.remove.length ? 'danger' : 'primary'} busy={act.busy} disabledReason={why} onClick={() => void go()}>{p ? t('plan.verb', { do: asked.do, names }) : t('plan.short', { do: asked.do })}</Button>
      </>
    }>
      <div className="flex flex-col gap-4">
        {state.loading && <p role="status" className="text-soft">{t('plan.waiting')}</p>}
        <DialogView state={state} skeleton="text">{(x) => (
          <div className="flex flex-col gap-4">
            <p className="text-pretty">{t('plan.sum', { install: x.install.length, update: x.update.length, services: x.services.length, ports: x.services.flatMap((s) => s.ports ?? []).length, remove: x.remove.length })}</p>
            {x.do !== 'remove' && <p className="text-soft">{t('plan.size', { load: format.bytes(x.download), disk: format.bytes(Math.abs(x.disk)), less: String(x.disk < 0), known: String(x.free >= 0), free: format.bytes(x.free) })}</p>}
            {x.do === 'remove' && x.disk < 0 && <p className="text-soft">{t('plan.frees', { size: format.bytes(-x.disk) })}</p>}
            {x.problem && <Stands p={x} />}
            {x.quiet && <Notice tone="warning" title={x.quiet.message}>{t('plan.quiet')}</Notice>}
            <PartList title={t('plan.removes', { count: x.remove.length })} list={x.remove} open />
            <PartList title={t('plan.updates', { count: x.update.length, do: x.do })} list={x.update} open={x.update.length <= 12} />
            <PartList title={t('plan.installs', { count: x.install.length })} list={x.install} open={x.install.length <= 12} />
            {x.parents.length > 0 && <p>{t('plan.parents', { list: format.list(x.parents.slice(0, 8).map((y) => y.name)), of: x.parents[0]!.of })}</p>}
            {x.services.length > 0 && <ul className="list-disc pl-5">{x.services.map((s) => <li key={s.service}>{t('plan.service', { name: s.service, count: s.ports?.length ?? 0, ports: (s.ports ?? []).join(', ') })}</li>)}</ul>}
            {x.uses.length > 0 && <div><p className="font-semibold">{t(x.do === 'remove' ? 'plan.usedBy' : 'plan.interrupts')}</p><p>{format.list([...new Set(x.uses.map((u) => u.projectName || u.title || u.name))].slice(0, 20))}</p></div>}
            {x.left.length > 0 && <Left list={x.left} />}
            {x.kept && <p>{t('plan.kept', { date: format.date(x.kept) })}</p>}
            {x.server && <p>{t('plan.server')}</p>}
            {x.ssh && <p>{t('plan.ssh')}</p>}
          </div>
        )}</DialogView>
        {p && !automatic && (
          <div className="flex flex-col gap-3 border-t border-line pt-3">
            {asked.do === 'install' && <>
              <Checkbox checked={!!asked.recommended} onChange={(v) => setAsked({ ...asked, recommended: v })} label={t('choose.recommended')} hint={t('choose.recommendedHint')} />
              <Checkbox checked={start} onChange={setStart} label={t('choose.start')} hint={t('choose.startHint')} />
            </>}
            {asked.do === 'remove' && <>
              <RemoveAlso asked={asked} set={setAsked} idle={p.idle} />
              {needed && <Checkbox checked={anyway} onChange={setAnyway} label={t('choose.anyway')} hint={t('choose.anywayHint')} />}
            </>}
            {change === 'update' && <>
              <Choice label={t('restore.label')} value={restore ?? (p.restore.copies ? 'copies' : 'none')} onChange={setRestore} options={[
                ...(p.restore.copies ? [{ value: 'copies' as const, label: t('restore.copies'), hint: t('restore.copiesHint', { names: format.list(p.restore.projects.map((x) => x.name)) }) }] : []),
                { value: 'none', label: t('restore.none'), hint: t('restore.returns', { count: p.restore.returns, all: p.restore.updates }) },
              ]} />
              <p className="text-small text-soft">{t('restore.honest')}</p>
              <SettingsChoice value={settings} set={setSettings} />
              <Checkbox checked={keep} onChange={setKeep} label={t('choose.keep')} hint={t('choose.keepHint')} />
            </>}
          </div>
        )}
        {act.fault && <FaultNotice fault={act.fault} />}
        {act.fault && /^PKG-(PLAN-OLD|CHANGED)$/.test(act.fault.code) && <div><Button onClick={() => { act.clear(); state.retry(); }}>{t('plan.again')}</Button></div>}
      </div>
    </Dialog>
  );
}

/** What stands in the way, with the way around it. */
function Stands({ p }: { p: Preview }) {
  const t = useT('packages');
  const f = p.problem!;
  const clean = f.code === 'PKG-04-E3' && has('disks');
  return (
    <Notice tone={f.code === 'PKG-04-E3' ? 'danger' : 'warning'} title={f.message} action={clean ? { label: t('plan.clean'), run: () => openApp('disks', { tab: 'rescue' }) } : undefined}>
      {f.next && <p>{f.next}</p>}
      {f.code === 'PKG-02-E1' && <div className="mt-1 flex flex-wrap gap-2">{p.restore.projects.map((x) => <Button key={x.id} small onClick={() => openObject(x)}>{t('plan.project', { name: x.name })}</Button>)}</div>}
    </Notice>
  );
}

function PartList({ title, list, open }: { title: string; list: Part[]; open?: boolean }) {
  const t = useT('packages');
  if (!list.length) return null;
  return (
    <Disclosure title={title} open={open}>
      <PlainTable label={title} head={[t('parts.name'), t('parts.version'), t('parts.why')]} rows={list.map((x) => ({
        key: `${x.name} ${x.arch}`,
        cells: [x.name, x.from && x.to ? `${x.from} → ${x.to}` : (x.to ?? x.from ?? ''), x.asked ? t('parts.asked') : x.unused ? t('parts.unused') : (x.summary ?? t('parts.along'))],
      }))} />
    </Disclosure>
  );
}

function RemoveAlso({ asked, set, idle }: { asked: Asked; set: (a: Asked) => void; idle: Part[] }) {
  const t = useT('packages');
  const { o } = useShop();
  return (
    <>
      {o?.family !== 'dnf' && <Checkbox checked={!!asked.purge} onChange={(v) => set({ ...asked, purge: v })} label={t('choose.purge')} hint={t('choose.purgeHint')} />}
      {(idle.length > 0 || asked.unused) && <Checkbox checked={!!asked.unused} onChange={(v) => set({ ...asked, unused: v })} label={t('choose.unused', { count: idle.length })} hint={idle.length > 0 ? t('choose.unusedHint', { names: idle.slice(0, 12).map((x) => x.name).join(', '), more: Math.max(0, idle.length - 12) }) : undefined} />}
    </>
  );
}

function SettingsChoice({ value, set }: { value: 'show' | 'mine' | 'new'; set: (v: 'show' | 'mine' | 'new') => void }) {
  const t = useT('packages');
  const { o } = useShop();
  // The other family decides this by itself and keeps what was changed.
  const all = o?.family === 'dnf' ? (['show', 'mine'] as const) : (['show', 'mine', 'new'] as const);
  return <Choice label={t('differ.label')} value={value} onChange={set} options={all.map((v) => ({ value: v, label: t(`differ.${v}`), hint: t(`differ.${v}Hint`) }))} />;
}
