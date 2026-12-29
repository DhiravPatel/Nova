import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, isOver, openApp, toFault, useAction, useJob, useWish, wish, isCancelled, type Fault, type Job } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, CodeBlock, Dialog, Disclosure, Field, Form, JobProgress, Notice, SearchInput, Select, TextInput, View } from '@/ui';
import type { Gone, Room, Started, Template } from './types.ts';
import { useStack } from './work.tsx';

/** Letters, digits and dashes: the name becomes a folder and part of an address. */
export const nameFits = (v: string) => /^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(v);

export interface Made { project: string; job: Job }

export function CreateDialog({ first, onClose, onMade, onImport }: { first: string; onClose: () => void; onMade: (m: Made) => void; onImport: (folder: string) => void }) {
  const t = useT('prj');
  const list = useWish<Template[]>('projects.templates');
  const room = useWish<Room>('projects.room');
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('create.title')} description={t('create.body')}>
      <View state={list} skeleton="cards">{(l) => <CreateForm list={l} room={room.data} first={first || room.data?.suggested || l[0]!.id} onClose={onClose} onMade={onMade} onImport={onImport} />}</View>
    </Dialog>
  );
}

function CreateForm({ list, room, first, onClose, onMade, onImport }: { list: Template[]; room: Room | undefined; first: string; onClose: () => void; onMade: (m: Made) => void; onImport: (folder: string) => void }) {
  const t = useT('prj');
  const stackOf = useStack();
  // Until somebody chooses, the suggestion counts, also when it arrives after the first typed letters.
  const [picked, setId] = useState('');
  const id = list.find((x) => x.id === (picked || first))?.id ?? list[0]!.id;
  const [search, setSearch] = useState('');
  const [name, setName] = useState('');
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [git, setGit] = useState(true);
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const chosen = list.find((x) => x.id === id)!;
  const words = search.toLowerCase().split(/\s+/).filter(Boolean);
  const seen = list.filter((x) => { const s = `${x.title} ${x.summary} ${stackOf(x.stack)}`.toLowerCase(); return words.every((w) => s.includes(w)); });
  const own = useMemo(() => Object.fromEntries(chosen.questions.map((q) => [q.id, answers[q.id] ?? q.start])), [chosen, answers]);
  const go = async (anyway?: boolean) => {
    setBusy(true);
    setFault(null);
    try {
      onMade(await wish('projects.create', { template: id, name: name.trim(), answers: own, git, ...(anyway && { anyway }) }));
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    } finally {
      setBusy(false);
    }
  };
  const needs = Math.max(chosen.memoryMB, chosen.buildMB) * 2 ** 20;
  return (
    <Form submit={t('create.go')} busy={busy} onCancel={onClose} onSubmit={() => go()}
      fault={fault && !['PRJ-01-E2', 'PRJ-01-E3'].includes(fault.code) ? fault : null}>
      <Field label={t('create.name')} hint={room ? t('create.place', { folder: `${display(room.parent)}/${name.trim() || '…'}` }) : undefined} required check={() => (name.trim() && !nameFits(name.trim()) ? t('create.nameWrong') : null)}>
        <TextInput mono autoFocus value={name} onChange={setName} autoComplete="off" />
      </Field>
      {list.length > 8 && <SearchInput label={t('create.search')} value={search} onChange={setSearch} />}
      {seen.length === 0 && <p className="text-soft">{t('create.none')}</p>}
      <Choice label={t('create.template')} value={id} onChange={(v) => { setId(v); setFault(null); }}
        options={seen.map((x) => ({ value: x.id, label: x.title, hint: `${x.summary} ${x.memoryMB ? t('create.needs', { memory: format.bytes(Math.max(x.memoryMB, x.buildMB) * 2 ** 20, { binary: true }), time: format.duration(x.seconds * 1000) }) : ''}` }))} />
      {room && needs > room.memory && fault?.code !== 'PRJ-01-E3' && <Notice tone="warning">{t('create.tight', { needs: format.bytes(needs, { binary: true }), free: format.bytes(room.memory, { binary: true }) })}</Notice>}
      {chosen.questions.map((q) => <Field key={`${id}-${q.id}`} label={q.label}><TextInput value={own[q.id]!} onChange={(v) => setAnswers({ ...answers, [q.id]: v })} /></Field>)}
      <Checkbox checked={git} onChange={setGit} label={t('create.git')} hint={t('create.gitHint')} />
      <Contents id={id} />
      {fault?.code === 'PRJ-01-E2' && <Notice tone="warning" title={fault.message} action={{ label: t('create.bring'), run: () => onImport(String(fault.data?.['path'] ?? '')) }}>{fault.next}</Notice>}
      {fault?.code === 'PRJ-01-E3' && <Notice tone="warning" title={fault.message} action={{ label: t('create.anyway'), run: () => go(true) }}>{fault.next}</Notice>}
    </Form>
  );
}

/** Everything a template writes and runs, readable before it is used. */
function Contents({ id }: { id: string }) {
  const t = useT('prj');
  const [at, setAt] = useState('');
  const full = useWish<Template>('projects.template', { template: id }, { keep: true });
  return (
    <Disclosure title={t('create.contents')}>
      <View state={full} skeleton="text">
        {(x) => {
          const files = x.files ?? [];
          const file = files.find((f) => f.path === at) ?? files[0];
          return (
            <div className="flex flex-col gap-3">
              {x.dependencies.length > 0 && <div><h3 className="mb-1 font-semibold">{t('create.installs')}</h3><p className="flex flex-wrap gap-1">{x.dependencies.map((d) => <Badge key={d}>{d}</Badge>)}</p></div>}
              {x.parts.map((p) => <div key={p.id}><h3 className="mb-1 font-semibold">{t('create.runs')}</h3>{p.command ? <CodeBlock wrap label={p.name} text={p.command} /> : <p>{t('create.static')}</p>}</div>)}
              {file && <><Field label={t('create.file')}><Select value={file.path} onChange={setAt} options={files.map((f) => ({ value: f.path, label: f.path }))} /></Field><div className="max-h-72 overflow-auto"><CodeBlock label={file.path} text={file.content} /></div></>}
            </div>
          );
        }}
      </View>
    </Disclosure>
  );
}

export function Making({ made, onClose, onOpen }: { made: Made; onClose: () => void; onOpen: (project: string) => void }) {
  const t = useT('prj');
  const job = useJob(made.job.id) ?? made.job;
  const over = isOver(job);
  const out = job.result as Started | undefined;
  const undo = useAction<{ project: string }, Gone>('projects.undo', { done: () => t('create.undone'), undo: (o) => (o.undo ? { action: 'files.undo', input: { id: o.undo } } : null), onDone: onClose });
  const calm = job.state === 'succeeded' && !out?.asks && out?.repository !== 'without-commit';
  useEffect(() => { if (calm) onOpen(made.project); }, [calm, made.project, onOpen]);
  return (
    <Dialog open sticky onClose={() => (over ? onOpen(made.project) : onClose())} title={job.title}
      footer={over && <><Button variant="danger" busy={undo.busy} onClick={() => undo.run({ project: made.project })}>{t('create.remove')}</Button><Button variant="primary" onClick={() => onOpen(made.project)}>{t(job.state === 'succeeded' ? 'create.open' : 'create.keep')}</Button></>}>
      {!over && <><JobProgress job={job} /><p className="mt-3 text-small text-soft">{t('create.close')}</p></>}
      {job.error && job.state !== 'stopped' && <Notice tone="warning" title={job.error.message}>{job.error.next}</Notice>}
      {job.state === 'stopped' && <Notice title={t('create.stopped')}>{t('create.stoppedBody')}</Notice>}
      {job.state === 'succeeded' && (
        <div className="flex flex-col gap-3">
          <Notice tone="success" title={out?.port ? t('create.done', { port: String(out.port) }) : t('create.ready')} />
          {out?.repository === 'without-commit' && <Notice title={t('create.noCommit')} {...(can('git.use') && { action: { label: t('home.git'), run: () => { onOpen(made.project); openApp('git', { project: made.project }); } } })}>{t('create.noCommitBody')}</Notice>}
          {!!out?.asks && <Notice title={t('create.asks', { count: out.asks })}>{t('create.asksBody')}</Notice>}
        </div>
      )}
    </Dialog>
  );
}
