import { Check, MessageSquare, Pencil, RotateCcw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, canOpenObject, openApp, openObject, useAction, useMe, useWindow, useWish, type Fault } from '@/sdk';
import { Badge, Button, Checkbox, Code, Dialog, Empty, Field, Form, IconButton, LineButton, Notice, NumberInput, Page, Select, State, TextArea, Time, Toolbar, View } from '@/ui';
import { ProjectSelect } from './Activity.tsx';
import type { Comment, Comments, Named, Project, Reader } from './types.ts';

interface About { kind: string; id: string; name: string }
interface Write { kind?: string; id: string; text: string; mentions: string[]; line?: number; anyway?: boolean }
const MOST = 5000;
const show = (c: Comment) => ({ kind: c.object.kind, id: c.object.id, name: c.object.name });

/** Comments on one thing, or the open ones of a project (COL-04). What people write is shown as plain text. */
export function CommentsPage({ about, projects, project, choose }: { about?: About; projects: Project[]; project: string; choose: (id: string) => void }) {
  return about ? <OnThing key={`${about.kind} ${about.id}`} about={about} /> : <OfProject projects={projects} project={project} choose={choose} />;
}

function OfProject({ projects, project, choose }: { projects: Project[]; project: string; choose: (id: string) => void }) {
  const t = useT('col');
  const { setParams } = useWindow();
  const [all, setAll] = useState(false);
  const state = useWish<Comments>('comments.project', { project, all }, { enabled: !!project, on: 'comment.*', keep: true });
  const name = projects.find((p) => p.id === project)?.name ?? '';
  return (
    <Page toolbar={
      <Toolbar label={t('tab.comments')}>
        <ProjectSelect projects={projects} value={project} choose={choose} all={t('project.choose')} />
        {project && <Checkbox checked={all} onChange={setAll} label={t('comments.withDone')} />}
        <Toolbar.Space />
        {project && <Button icon={MessageSquare} onClick={() => setParams({ kind: 'project', id: project, name })}>{t('comments.onProject')}</Button>}
      </Toolbar>}>
      {!project ? <Empty icon={MessageSquare} title={t('comments.pick')} body={t('comments.pickBody')} /> : (
        <View state={state} isEmpty={(d) => !d.comments.length} empty={{ icon: MessageSquare, title: t('comments.none'), body: t('comments.noneBody') }}>
          {(d) => (
            <ul aria-label={t('tab.comments')} className="flex flex-col divide-y divide-line">
              {d.comments.map((c) => (
                <li key={c.id}>
                  <LineButton label={t('comments.openOn', { name: c.object.name })} onClick={() => setParams(show(c))}>
                    <span className="flex min-w-0 flex-col py-1 text-start">
                      <span className="text-small text-soft">{c.object.name}{c.line ? `:${c.line}` : ''} · {c.by} · <Time at={c.at} /></span>
                      <span className="line-clamp-2 [overflow-wrap:anywhere]">{c.body}</span>
                    </span>
                    {c.doneAt && <State tone="success">{t('comments.done')}</State>}
                  </LineButton>
                </li>
              ))}
            </ul>
          )}
        </View>
      )}
    </Page>
  );
}

function OnThing({ about }: { about: About }) {
  const t = useT('col');
  const { setParams } = useWindow();
  const on = { kind: about.kind, id: about.id };
  const [done, setDone] = useState(false);
  const state = useWish<Comments>('comments.list', on, { on: 'comment.*', keep: true });
  const list = state.data?.comments.filter((c) => done || !c.doneAt) ?? [];
  const closed = (state.data?.comments.length ?? 0) - (state.data?.open ?? 0);
  const thing = { ...on, name: about.name };
  const gone = state.data?.comments[0]?.gone;
  return (
    <Page toolbar={
      <Toolbar label={t('tab.comments')}>
        <Button variant="quiet" onClick={() => setParams({ kind: undefined, id: undefined, name: undefined })}>{t('comments.all')}</Button>
        <strong className="max-w-72 truncate">{about.name || about.id}</strong>
        {!!state.data?.open && <Badge tone="info">{t('comments.openCount', { count: state.data.open })}</Badge>}
        <Toolbar.Space />
        {closed > 0 && <Checkbox checked={done} onChange={setDone} label={t('comments.withDone')} />}
        {!gone && canOpenObject(thing) && <Button onClick={() => openObject(thing)}>{t('comments.show')}</Button>}
      </Toolbar>} footer={state.data && !gone ? <Composer about={about} /> : undefined}>
      <View state={state} isEmpty={() => !list.length} empty={{ icon: MessageSquare, title: t('comments.first'), body: t('comments.firstBody') }}>
        {() => <ul aria-label={t('tab.comments')} className="flex flex-col gap-3 p-(--pad)">{list.map((c) => <li key={c.id}><One c={c} /></li>)}</ul>}
      </View>
    </Page>
  );
}

function One({ c }: { c: Comment }) {
  const t = useT('col');
  const [edit, setEdit] = useState(false);
  const mark = useAction<{ id: string; done: boolean }>('comments.done', { done: (_, i) => t(i.done ? 'comments.marked' : 'comments.reopened'), undo: (_, i) => ({ action: 'comments.done', input: { ...i, done: !i.done } }), invalidate: ['comments.list', 'comments.project'] });
  const remove = useAction<{ id: string }>('comments.remove', { done: () => t('comments.removed'), invalidate: ['comments.list', 'comments.project'] });
  const [sure, setSure] = useState(false);
  return (
    <article className="rounded-md border border-line p-3">
      <header className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1">
        <strong className="[overflow-wrap:anywhere]">{c.by}</strong><span className="text-small text-soft"><Time at={c.at} />{c.editedAt && <> · {t('comments.edited')}</>}</span>
        {!!c.line && <Badge>{t('comments.line', { line: c.line })}</Badge>}
        {c.doneAt && <State tone="success">{t('comments.doneBy', { name: c.doneBy ?? '' })}</State>}
        <span className="flex-1" />
        <IconButton small plain icon={c.doneAt ? RotateCcw : Check} label={t(c.doneAt ? 'comments.reopen' : 'comments.mark')} onClick={() => void mark.run({ id: c.id, done: !c.doneAt })} />
        {c.mine && !c.gone && <IconButton small plain icon={Pencil} label={t('comments.edit')} onClick={() => setEdit(true)} />}
        {(c.mine || can('people.manage')) && <IconButton small plain icon={Trash2} label={t('comments.remove')} onClick={() => setSure(true)} />}
      </header>
      {c.anchor && <p className="mb-1 truncate"><Code>{c.anchor}</Code></p>}
      <p className="whitespace-pre-wrap [overflow-wrap:anywhere]">{c.body}</p>
      {c.mentions.length > 0 && <p className="mt-1 text-small text-soft">{t('comments.told', { names: c.mentions.map((m) => m.name).join(', ') })}</p>}
      {edit && <Dialog open sticky onClose={() => setEdit(false)} title={t('comments.edit')}><Editor first={c.body} mentioned={c.mentions} about={show(c)} id={c.id} onClose={() => setEdit(false)} /></Dialog>}
      {sure && <Dialog open alert size="small" onClose={() => setSure(false)} title={t('comments.removeAsk')} description={t('comments.removeBody')} footer={<><Button onClick={() => setSure(false)}>{t('comments.keep')}</Button><Button variant="danger" busy={remove.busy} onClick={() => void remove.run({ id: c.id }).then(() => setSure(false))}>{t('comments.remove')}</Button></>} />}
    </article>
  );
}

const Composer = ({ about }: { about: About }) => <div className="w-full"><Editor about={about} /></div>;

/** Writes a comment, or changes one. A mention is chosen from a list, so that it always means one person. */
function Editor({ about, id, first = '', mentioned = [], onClose }: { about: About; id?: string; first?: string; mentioned?: Named[]; onClose?: () => void }) {
  const t = useT('col');
  const me = useMe();
  // Not kept in the browser: somebody may have pasted a secret by mistake.
  const [text, setText] = useState(first);
  const [who, setWho] = useState<Named[]>(mentioned);
  const [line, setLine] = useState<number | null>(null);
  const [tries, setTries] = useState(0);
  const readers = useWish<Reader[]>('comments.people', { kind: about.kind, id: about.id });
  const send = useAction<Write>(id ? 'comments.edit' : 'comments.add', { faults: 'inline', invalidate: ['comments.list', 'comments.project'] });
  const go = async (more: Partial<Write> = {}) => {
    const body = more.text ?? text;
    const out = await send.run({ ...(id ? { id } : { kind: about.kind, id: about.id }), text: body.trim(), mentions: who.map((w) => w.person), ...(line && { line }), ...(more.anyway && { anyway: true }) });
    if (out === undefined) return;
    setText(''); setWho([]); setLine(null); setTries((n) => n + 1);
    onClose?.();
  };
  const others = (readers.data ?? []).filter((r) => r.person !== me.person.id && !who.some((w) => w.person === r.person));
  const f: Fault | null = send.fault;
  const hidden = f?.code === 'COL-SECRET' ? String(f.data?.['hidden'] ?? '') : '';
  const blind = f?.code === 'COL-04-E1' ? { name: String(f.data?.['name'] ?? ''), person: String(f.data?.['person'] ?? ''), project: String(f.data?.['project'] ?? ''), manage: f.data?.['manage'] === true } : undefined;
  return (
    <Form key={tries} submit={t(id ? 'comments.save' : 'comments.send')} busy={send.busy} fault={hidden || blind ? null : f} onSubmit={() => go()} {...(onClose && { onCancel: onClose })}>
      {hidden && f && (
        <Notice tone="warning" title={f.message}>
          <p>{f.next}</p>
          <div className="mt-2 flex flex-wrap gap-2"><Button small variant="primary" onClick={() => { setText(hidden); void go({ text: hidden }); }}>{t('comments.hide')}</Button><Button small onClick={() => void go({ anyway: true })}>{t('comments.noSecret')}</Button></div>
        </Notice>
      )}
      {blind && f && (
        <Notice tone="warning" title={f.message} {...(blind.manage && blind.project && { action: { label: t('comments.giveAccess'), run: () => openApp('projects', { project: blind.project, tab: 'people' }) } })}>
          <Button small variant="quiet" onClick={() => { setWho((l) => l.filter((w) => w.person !== blind.person)); send.clear(); }}>{t('comments.without', { name: blind.name })}</Button>
        </Notice>
      )}
      <Field label={t('comments.text')} hint={t('comments.textHint', { left: MOST - [...text].length })} required check={() => ([...text].length > MOST ? t('comments.tooLong', { most: MOST }) : null)}>
        <TextArea value={text} onChange={setText} rows={id ? 6 : 3} />
      </Field>
      <div className="flex flex-wrap items-end gap-3">
        {others.length > 0 && <Select small label={t('comments.mention')} value="" onChange={(p) => { const r = others.find((x) => x.person === p); if (r) setWho((l) => [...l, r]); }} options={[{ value: '', label: t('comments.mention') }, ...others.map((r) => ({ value: r.person, label: r.name, ...(!r.sees && { hint: t('comments.blind') }) }))]} />}
        {who.map((w) => <Button key={w.person} small aria-label={t('comments.without', { name: w.name })} onClick={() => setWho((l) => l.filter((x) => x !== w))}>{`@${w.name} ×`}</Button>)}
        {!id && about.kind === 'file' && <Field label={t('comments.lineLabel')}><NumberInput value={line} min={1} max={10_000_000} onChange={setLine} /></Field>}
      </div>
    </Form>
  );
}
