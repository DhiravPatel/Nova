import { Pencil, Save, ShieldCheck, Wrench } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { ask, format, can, notify, useRun, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Dialog, FaultNotice, Field, Form, JobProgress, Notice, Page, Progress, TextInput, Toolbar, View } from '@/ui';
import { DatabasePage } from './Database.tsx';
import type { Connection, FileChecked, FileLook, FileMade, Overview } from './types.ts';
import { useOverview, useParams } from './work.tsx';

const none: Overview = { connections: [], found: [], partial: [], left: [], projects: [], limits: { connections: 5, ask: 100, rows: 1000, timeoutMs: 30_000, hide: '', exportRows: 100_000 } };

/** A SQLite file as a database. It begins with looking only. */
export function FilePage({ path }: { path: string }) {
  const t = useT('dbs');
  const { go } = useParams();
  const { phone } = useWindow();
  const [write, setWrite] = useState(false);
  const [to, setTo] = useState<'copy' | 'rescue'>();
  const [sick, setSick] = useState<string[]>();
  const overview = useOverview();
  const state = useWish<{ connection: Connection; look: FileLook }>('databases.file.open', { path, ...(write && { write }) }, { keep: true });
  const { retry } = state;
  const busy = state.fault?.code === 'DBS-21-E1';
  const damaged = state.fault?.code === 'DBS-21-E2';
  const unsettled = state.fault?.code === 'DBS-FILE-UNSETTLED' && !write;
  useEffect(() => {
    if (!busy) return;
    const i = setInterval(retry, 2000);
    return () => clearInterval(i);
  }, [busy, retry]);
  const check = useRun<{ path: string }, FileChecked>('databases.file.check', (r) => { setSick(r && !r.ok ? r.problems : undefined); if (r?.ok) notify({ tone: 'success', text: t('file.healthy') }); });
  const change = async () => {
    if (write) return setWrite(false);
    if ((await ask({ title: t('file.writeTitle'), body: t('file.writeBody'), verb: t('file.write'), keep: t('file.readOn') })) === 'yes') setWrite(true);
  };
  const name = path.split('/').at(-1)!;
  const target = to && <Target path={path} what={to} onClose={() => setTo(undefined)} />;
  if (busy || damaged || unsettled) {
    return (
      <Page padded toolbar={<Toolbar label={display(name)}><Button onClick={() => go({})}>{t('back')}</Button></Toolbar>}>
        {busy ? <div className="flex flex-col gap-4"><Notice tone="warning" title={t('file.busy')}>{t('file.busyBody')}</Notice><Progress label={t('file.trying')} /></div>
          : unsettled ? <div className="flex flex-col items-start gap-3"><FaultNotice fault={state.fault!} />{can('databases.write') && <Button icon={Pencil} onClick={change}>{t('file.write')}</Button>}</div>
            : <Notice tone="danger" title={t('file.damaged')} action={{ label: t('file.rescue'), icon: Wrench, run: () => setTo('rescue') }}>{t('file.damagedBody')}</Notice>}
        {target}
      </Page>
    );
  }
  return (
    <View state={state}>
      {({ connection: c, look: l }) => (
        <>
          <DatabasePage c={c} o={overview.data ?? none} phone={phone} back={() => go({})} file={
            <div className="flex flex-col gap-2">
              {l.missing && <Notice tone="warning" title={t('file.missing')}>{t('file.missingBody')}</Notice>}
              {l.network && <Notice tone="warning" title={t('file.network')}>{t('file.networkBody')}</Notice>}
              {sick && <Notice tone="danger" title={t('file.damaged')} action={{ label: t('file.rescue'), icon: Wrench, run: () => setTo('rescue') }}><p>{t('file.damagedBody')}</p><ul className="list-disc pl-5">{sick.slice(0, 5).map((x) => <li key={x}>{x}</li>)}</ul></Notice>}
              {write && l.used && <Notice tone="warning">{t('file.used')}</Notice>}
              {check.fault && <FaultNotice fault={check.fault} />}
              <div className="flex flex-wrap items-center gap-2"><span className="min-w-0 font-mono text-small text-soft [overflow-wrap:anywhere]">{display(path)}</span><span className="text-small text-soft">{t('file.facts', { size: format.bytes(l.bytes), time: format.dateTime(l.modifiedAt), owner: l.owner })}</span>
                <span className="ml-auto flex flex-wrap gap-2">
                  {can('databases.write') && <Button small icon={Pencil} disabledReason={!l.writable && !write ? t('file.mayNot') : undefined} onClick={change}>{t(write ? 'file.readOn' : 'file.write')}</Button>}
                  <Button small icon={ShieldCheck} busy={check.busy} onClick={() => check.go({ path })}>{t('file.check')}</Button>
                  <Button small icon={Save} onClick={() => setTo('copy')}>{t('file.copy')}</Button>
                </span></div>
              {check.job && <JobProgress job={check.job} compact />}
            </div>
          } />
          {target}
        </>
      )}
    </View>
  );
}

function Target({ path, what, onClose }: { path: string; what: 'copy' | 'rescue'; onClose: () => void }) {
  const t = useT('dbs');
  const [to, setTo] = useState(() => path.replace(/(\.[^./]+)?$/, (x) => (what === 'copy' ? `-copy${x}` : `-rescued${x}`)));
  const [made, setMade] = useState<FileMade>();
  const run = useRun<{ path: string; to: string }, FileMade>(`databases.file.${what}`, (r) => {
    if (r?.tables) return setMade(r);
    notify({ tone: 'success', text: t(`file.${what}Done`, { file: display(r?.path ?? to) }), ...(r && { body: format.bytes(r.size) }) });
    onClose();
  });
  return (
    <Dialog open onClose={onClose} title={t(`file.${what}`)} description={made ? undefined : t(`file.${what}Body`)}>
      {made ? (
        <div className="flex flex-col gap-4">
          <Notice tone="success" title={t('file.rescueDone', { file: display(made.path) })}>{format.bytes(made.size)}</Notice>
          <ul className="flex flex-col gap-1">{made.tables!.map((x) => <li key={x.name}><span className="font-semibold">{display(x.name)}</span> {t('export.rows', { count: x.rows })}{x.lost !== 0 && ` · ${x.lost < 0 ? t('file.lostSome') : t('file.lost', { count: x.lost })}`}</li>)}</ul>
          {!!made.left?.length && <Notice tone="warning" title={t('file.left')}>{format.list(made.left.map(display))}</Notice>}
          <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('import.close')}</Button></div>
        </div>
      ) :
      run.job ? <JobProgress job={run.job} /> : <Form submit={t(`file.${what}`)} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.go({ path, to: to.trim() })}><Field label={t('file.to')} required check={() => (to.trim().startsWith('/') && to.trim() !== path ? null : t('file.toWrong'))}><TextInput mono value={to} onChange={setTo} /></Field></Form>}
    </Dialog>
  );
}
