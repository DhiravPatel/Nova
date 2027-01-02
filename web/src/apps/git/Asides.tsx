import { Archive, PackageOpen, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Empty, Field, Form, Notice, Page, Split, Table, TextInput, Time, Toolbar, View } from '@/ui';
import { AuthorDialog } from './dialogs.tsx';
import { DiffView } from './DiffView.tsx';
import type { Aside, Diff, FileChange, Status, Where } from './types.ts';

const all = ['git.status', 'git.asides', 'git.diff', 'git.points'];
interface Brought { point?: string; files: number; conflicts: string[]; kept?: boolean }

/** Changes laid aside, to be taken up again later. */
export function AsidesTab({ where, status }: { where: Where; status?: Status }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const list = useWish<Aside[]>('git.asides', where, { on: 'git.*' });
  const [putting, setPutting] = useState(false);
  const open = list.data?.find((a) => a.id === params.aside);
  const put = () => setPutting(true);
  const old = list.data?.filter((a) => a.old).length ?? 0;
  return (
    <Page toolbar={<Toolbar label={t('tab.asides')}><Button icon={Archive} disabledReason={status?.total ? undefined : t('aside.nothing')} onClick={put}>{t('aside.put')}</Button></Toolbar>}>
      {old > 0 && <div className="p-2"><Notice tone="info">{t('aside.old', { count: old })}</Notice></div>}
      <View state={list} isEmpty={(l) => l.length === 0} empty={{ icon: Archive, title: t('aside.empty'), body: t('aside.emptyBody') }}>
        {(l) => <Split label={t('history.border')} size={380} min={240} detail={!!open} narrowBelow={640}
          start={<Table label={t('tab.asides')} rows={l} rowKey={(a) => a.id} fileName={false} sortedByServer onOpen={(a) => setParams({ aside: a.id, file: undefined })}
            columns={[
              { id: 'name', header: t('file.name'), value: (a) => display(a.name), sortable: false, cell: (a) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{display(a.name) || t('aside.unnamed')}</span>{a.old && <Badge tone="warning">{t('aside.isOld')}</Badge>}</span> },
              { id: 'branch', header: t('aside.branch'), value: (a) => display(a.branch), sortable: false, width: 120, hideBelow: 420 },
              { id: 'at', header: t('history.at'), value: (a) => a.at, cell: (a) => <Time at={a.at} />, sortable: false, width: 110 },
            ]} />}
          end={open ? <One key={open.id} where={where} entry={open} back={() => setParams({ aside: undefined, file: undefined })} /> : <Empty title={t('aside.choose')} />} />}
      </View>
      {putting && <PutAside where={where} onClose={() => setPutting(false)} />}
    </Page>
  );
}

function PutAside({ where, onClose }: { where: Where; onClose: () => void }) {
  const t = useT('git');
  const [name, setName] = useState('');
  const [fresh, setFresh] = useState(true);
  const put = useAction<Where & { name?: string; new: boolean }, Aside>('git.asides.put', {
    faults: 'inline', invalidate: all, onDone: onClose, done: (a) => t('aside.done', { count: a.total }), undo: (a) => ({ action: 'git.asides.bring', input: { ...where, id: a.id } }),
  });
  const send = () => put.run({ ...where, ...(name.trim() && { name: name.trim() }), new: fresh });
  if (put.fault?.code === 'GIT-04-E2') return <AuthorDialog onDone={send} onClose={put.clear} />;
  return (
    <Dialog open onClose={onClose} title={t('aside.put')} description={t('aside.body')}>
      <Form submit={t('aside.go')} busy={put.busy} fault={put.fault} onCancel={onClose} onSubmit={send}>
        <Field label={t('aside.name')} hint={t('aside.nameHint')}><TextInput autoFocus value={name} onChange={setName} /></Field>
        <Checkbox checked={fresh} onChange={setFresh} label={t('aside.new')} />
      </Form>
    </Dialog>
  );
}

function One({ where, entry, back }: { where: Where; entry: Aside; back: () => void }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const [off, setOff] = useState<string[]>([]);
  const files = useWish<FileChange[]>('git.asides.files', { ...where, id: entry.id });
  const diff = useWish<Diff>('git.asides.diff', { ...where, id: entry.id, path: params.file }, { enabled: !!params.file });
  const bring = useAction<Record<string, unknown>, Brought>('git.asides.bring', {
    faults: 'inline', invalidate: all, done: (o) => t(o.conflicts.length ? 'aside.broughtOpen' : 'aside.brought', { count: o.conflicts.length || o.files }),
    onDone: (o) => (o.conflicts.length ? setParams({ tab: undefined, aside: undefined, file: o.conflicts[0] }) : back()),
    undo: (o) => (o.point ? { action: 'git.restore', input: { ...where, point: o.point } } : null),
  });
  const drop = useAction<Where & { id: string }, { point: string }>('git.asides.remove', { invalidate: all, done: () => t('aside.removed'), onDone: back, undo: (o) => ({ action: 'git.restore', input: { ...where, point: o.point } }) });
  const chosen = files.data?.filter((f) => !off.includes(f.path)).map((f) => f.path) ?? [];
  const go = (more: object = {}) => bring.run({ ...where, id: entry.id, ...(off.length > 0 && { files: chosen }), ...more });
  const f = bring.fault;
  const clash = f?.code === 'GIT-08-E1';
  if (f?.code === 'GIT-04-E2') return <AuthorDialog onDone={() => go()} onClose={bring.clear} />;
  return (
    <div className="flex flex-col gap-3 p-(--pad)">
      <div className="flex flex-wrap items-center gap-2"><Button small variant="quiet" onClick={back}>{t('file.back')}</Button>
        <Button small variant="primary" icon={PackageOpen} busy={bring.busy} disabledReason={files.data && !chosen.length ? t('aside.none') : undefined} onClick={() => go()}>{t('aside.bring')}</Button>
        <Button small icon={Trash2} variant="danger" onClick={() => drop.run({ ...where, id: entry.id })}>{t('aside.remove')}</Button></div>
      <h2 className="text-title font-semibold [overflow-wrap:anywhere]">{display(entry.name) || t('aside.unnamed')}</h2>
      {entry.gone && <p className="text-soft">{t('aside.gone', { branch: display(entry.branch) })}</p>}
      {f && <Notice tone="warning" title={f.message} onClose={bring.clear} action={clash ? { label: t('aside.conflicts'), run: () => go({ conflicts: true }) } : undefined}>{clash ? t('aside.clash') : f.next}</Notice>}
      <View state={files} skeleton="text">
        {(l) => <ul>{l.map((x) => <li key={x.path} className="flex items-center gap-2 py-0.5"><Checkbox bare checked={!off.includes(x.path)} onChange={(on) => setOff((o) => (on ? o.filter((y) => y !== x.path) : [...o, x.path]))} label={t('aside.take', { name: display(x.path) })} /><Badge>{t(`kind.${x.kind}`)}</Badge><Button small variant="quiet" aria-pressed={params.file === x.path} onClick={() => setParams({ file: params.file === x.path ? undefined : x.path }, { replace: true })}>{display(x.path)}</Button></li>)}</ul>}
      </View>
      {!!params.file && <View state={diff} skeleton="text">{(d) => <DiffView diff={d} />}</View>}
    </div>
  );
}
