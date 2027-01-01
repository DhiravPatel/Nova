import { Download } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { download, format, toFault, useCan, useRun, useWindow, wish, type Fault } from '@/sdk';
import { Button, Checkbox, Code, Dialog, FaultNotice, Form, JobProgress, List, Notice, Skeleton } from '@/ui';
import { running } from './parts.tsx';
import { ref, type Gone, type Holds, type Ref, type Row } from './types.ts';

const MOST = 100;
type Volume = Holds['volumes'][number];
interface Input { targets: Ref[]; volumes?: string[]; stop?: boolean; lose?: boolean }

/** Removing with everything that belongs to it said before: storage, files inside, addresses, neighbours. */
export function Remove({ rows, onClose, gone }: { rows: Row[]; onClose: () => void; gone: (l: Gone[]) => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const save = useCan('containers.exec');
  const [holds, setHolds] = useState<Map<string, Holds>>();
  const [failed, setFailed] = useState<Fault | null>(null);
  const [round, setRound] = useState(0);
  const [volumes, setVolumes] = useState<string[]>([]);
  const [stop, setStop] = useState(false);
  const [lose, setLose] = useState(false);
  const name = rows.length === 1 ? rows[0]!.name : t('count', { count: rows.length });
  const ids = rows.map((r) => r.id).join(' ');
  useEffect(() => {
    let over = false;
    setFailed(null);
    void Promise.all(rows.map(async (r) => [r.id, await wish<Holds>('containers.holds', ref(r))] as const)).then((l) => { if (!over) setHolds(new Map(l)); }, (e: unknown) => { if (!over) setFailed(toFault(e)); });
    return () => { over = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the identities stand for the rows, which change with every measurement
  }, [ids, round]);
  const all = [...(holds?.values() ?? [])];
  const found = new Map<string, Volume>(all.flatMap((h) => h.volumes.map((v) => [v.name, v] as const)));
  const shared = (v: Volume) => v.users.filter((u) => !rows.some((r) => r.name === u));
  const addresses = [...new Set(all.flatMap((h) => h.addresses))];
  const neighbours = [...new Set(all.flatMap((h) => h.sharing))].filter((n) => !rows.some((r) => r.name === n));
  const inside = rows.filter((r) => (holds?.get(r.id)?.files ?? 0) > 0);
  const on = rows.filter((r) => running(r) || r.status === 'paused');
  const kept = all.reduce((n, h) => n + h.kept, 0);
  const run = useRun<Input, Gone[]>('containers.remove', (l) => { gone(l); onClose(); }, () => ({
    title: t('remove.title', { name }), body: t('remove.body'), verb: t('remove.verb', { name }), keep: t('remove.keep'), danger: true,
    losses: [...rows.map((r) => ({ name: r.name })), ...volumes.map((v) => ({ name: t('remove.volumeNamed', { name: v }), size: format.bytes(found.get(v)?.size ?? 0) }))],
  }));
  const why = rows.length > MOST ? t('remove.tooMany', { most: MOST }) : neighbours.length ? t('remove.neighbours', { names: neighbours.join(', ') }) : on.length && !stop ? t('remove.confirmStop') : inside.length && !lose ? t('remove.confirmLose') : !holds ? t('remove.looking') : undefined;
  return (
    <Dialog open sticky onClose={onClose} title={t('remove.title', { name })} description={t('remove.body')}>
      <Form danger submit={t('remove.verb', { name })} cancel={t('remove.keep')} onCancel={onClose} busy={run.busy} fault={run.fault} disabledReason={why}
        onSubmit={() => void run.go({ targets: rows.map(ref), ...(volumes.length && { volumes }), ...(stop && { stop }), ...(lose && { lose }) })}>
        {rows.length > 1 && <p className="[overflow-wrap:anywhere]">{rows.map((r) => r.name).join(', ')}</p>}
        {failed && <FaultNotice fault={failed} retry={() => setRound(round + 1)} />}
        {!holds && !failed && <div role="status"><span className="sr-only">{t('remove.looking')}</span><Skeleton shape="text" /></div>}
        {neighbours.length > 0 && <Notice tone="danger" title={t('remove.neighbours', { names: neighbours.join(', ') })}>{t('remove.neighboursBody')}</Notice>}
        {on.length > 0 && <Notice tone="warning" title={t('remove.running', { names: on.map((r) => r.name).join(', '), count: on.length })}><Checkbox checked={stop} onChange={setStop} label={t('remove.stop')} /></Notice>}
        {addresses.length > 0 && <Notice tone="warning" title={t('remove.addresses', { count: addresses.length })}>{addresses.join(', ')}</Notice>}
        {inside.length > 0 && (
          <Notice tone="warning" title={t('remove.inside', { size: format.bytes(inside.reduce((n, r) => n + holds!.get(r.id)!.inside, 0)) })}>
            {inside.map((r) => (
              <div key={r.id} className="my-1 flex flex-wrap items-center gap-2"><span>{r.name}: <Code>{holds!.get(r.id)!.some.slice(0, 3).join(', ')}</Code></span>{save && <Button small icon={Download} onClick={() => download('containers.save', ref(r))}>{t('remove.save', { name: r.name })}</Button>}</div>
            ))}
            <p>{t('remove.insideBody')}</p>
            <Checkbox checked={lose} onChange={setLose} label={t('remove.lose')} />
          </Notice>
        )}
        {found.size > 0 && (
          <section aria-label={t('remove.volumes')}>
            <h3 className="font-semibold">{t('remove.volumes')}</h3>
            <p className="mb-2 text-soft">{t('remove.volumesBody')}</p>
            <List label={t('remove.volumes')} items={[...found.values()]} itemKey={(v) => v.name} render={(v) => {
              const others = shared(v);
              const facts = [v.size >= 0 ? format.bytes(v.size) : '', v.nameless ? t('remove.nameless') : '', v.target].filter(Boolean).join(', ');
              return others.length ? <div><Code>{v.name}</Code><p className="text-small text-soft">{facts}. {t('remove.usedBy', { names: others.join(', ') })}</p></div>
                : <Checkbox checked={volumes.includes(v.name)} onChange={(c) => setVolumes(c ? [...volumes, v.name] : volumes.filter((x) => x !== v.name))} label={t('remove.volume', { name: v.name })} hint={facts} />;
            }} />
            {volumes.length > 0 && <div className="mt-2"><Notice tone="danger" title={t('remove.volumesGone', { count: volumes.length })}>{t('remove.noBackup')}</Notice></div>}
          </section>
        )}
        {kept > 0 && <p className="text-small text-soft">{t('remove.keptToo', { count: kept })}</p>}
        {run.job && <JobProgress job={run.job} />}
        {run.fault && !!run.fault.data?.['container'] && <Button small onClick={() => setParams({ container: String(run.fault!.data!['container']) })}>{t('open')}</Button>}
      </Form>
    </Dialog>
  );
}
