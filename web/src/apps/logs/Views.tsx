import { Bookmark, History, Pencil, Trash2 } from 'lucide-react';
import { useEffect, useEffectEvent, useState } from 'react';
import { useT } from '@/i18n';
import { toFault, useAction, useWindow, useWish, wish, notifyFault, type Params } from '@/sdk';
import { Badge, Button, Checkbox, Dialog, Field, Form, List, Notice, Page, SearchInput, Select, Table, TextInput, Time, Toolbar, View } from '@/ui';
import { fromView, levelsOf, read } from './choose.ts';
import type { Chosen, OpenedView, SavedView, ViewSpec, ViewVersion } from './types.ts';

const lists = ['logs.views', 'logs.views.versions', 'logs.views.open'];

/** Saved views: for oneself or a project (LOG-06). */
export function Views() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const list = useWish<{ views: SavedView[] }>('logs.views', {}, { keep: true });
  const [search, setSearch] = useState('');
  const [lost, setLost] = useState<OpenedView>();
  const [edit, setEdit] = useState<SavedView>();
  const [past, setPast] = useState<SavedView>();
  const remove = useAction<{ id: string }, SavedView>('logs.views.remove', { invalidate: lists, done: (v) => t('views.removed', { name: v.name }), undo: (v) => ({ action: 'logs.views.restore', input: { id: v.id } }) });
  const open = async (id: string) => {
    try {
      const v = await wish<OpenedView>('logs.views.open', { id });
      if (v.lost.length) setLost(v);
      else setParams(fromView(v));
    } catch (e) { notifyFault(toFault(e)); }
  };
  // A link of a runbook or a project: { view: 'views', open: id }.
  const link = typeof params.open === 'string' ? params.open : '';
  const follow = useEffectEvent((id: string) => {
    setParams({ open: undefined }, { replace: true });
    void open(id);
  });
  useEffect(() => { if (link) follow(link); }, [link]);
  const has = (v: SavedView) => `${v.name} ${v.description ?? ''} ${v.projectName ?? ''}`.toLowerCase().includes(search.toLowerCase());
  return (
    <Page toolbar={<Toolbar label={t('tab.views')}><div className="w-60"><SearchInput value={search} onChange={setSearch} label={t('views.search')} /></div></Toolbar>}>
      <View state={list} isEmpty={(d) => !d.views.some(has)} search={search ? { text: search, clear: () => setSearch('') } : undefined} empty={{ icon: Bookmark, title: t('views.none'), body: t('views.noneBody'), action: { label: t('views.toLogs'), run: () => setParams({ view: undefined }) } }}>
        {(d) => (
          <Table<SavedView> label={t('tab.views')} rows={d.views.filter(has)} rowKey={(v) => v.id} fileName={false} onOpen={(v) => void open(v.id)}
            menu={(rows) => (rows.length !== 1 ? [] : [
              { label: t('views.open'), icon: Bookmark, run: () => open(rows[0]!.id) }, { label: t('views.past'), icon: History, run: () => setPast(rows[0]) },
              { label: t('views.edit'), icon: Pencil, disabledReason: rows[0]!.canChange ? undefined : t('views.other'), run: () => setEdit(rows[0]) },
              'divider', { label: t('views.remove'), icon: Trash2, danger: true, disabledReason: rows[0]!.canChange ? undefined : t('views.other'), run: () => remove.run({ id: rows[0]!.id }) },
            ])}
            columns={[
              { id: 'name', header: t('views.name'), value: (v) => v.name, cell: (v) => <span className="flex min-w-0 items-center gap-2"><span className="truncate" title={v.description}>{v.name}</span>{v.home && <Badge>{t('views.onHome')}</Badge>}</span> },
              { id: 'for', header: t('views.for'), value: (v) => v.projectName ?? t('views.me'), width: 150 },
              { id: 'owner', header: t('views.owner'), value: (v) => v.owner, width: 150, hideBelow: 620 },
              { id: 'used', header: t('views.used'), value: (v) => v.usedAt, cell: (v) => (v.usedAt ? <Time at={v.usedAt} /> : t('views.never')), width: 130, hideBelow: 520 },
            ]} />
        )}
      </View>
      {lost && <Lost v={lost} onClose={() => setLost(undefined)} open={(p) => setParams(p)} />}
      {edit && <SaveView now={read(fromView(edit))} old={edit} onClose={() => setEdit(undefined)} />}
      {past && <Past v={past} onClose={() => setPast(undefined)} />}
    </Page>
  );
}

/** Some sources are gone; a replacement is suggested (LOG-06-E1). */
function Lost({ v, onClose, open }: { v: OpenedView; onClose: () => void; open: (p: Params) => void }) {
  const t = useT('log');
  const [use, setUse] = useState<Record<string, boolean>>(() => Object.fromEntries(v.lost.filter((l) => l.instead).map((l) => [l.key, true])));
  const sources = [...new Set(v.sources.flatMap((k) => { const l = v.lost.find((x) => x.key === k); return !l ? [k] : l.instead && use[k] ? [l.instead] : []; }))];
  return (
    <Dialog open onClose={onClose} title={v.lost[0]!.fault.message} description={v.lost[0]!.fault.next}>
      <Form submit={t('views.open')} onCancel={onClose} disabledReason={sources.length ? undefined : t('views.nothingLeft')} onSubmit={() => { open({ ...fromView(v), sources }); onClose(); }}>
        {v.lost.map((l) => (l.instead ? <Checkbox key={l.key} checked={!!use[l.key]} onChange={(x) => setUse((u) => ({ ...u, [l.key]: x }))} label={t('views.instead', { name: l.insteadName ?? '', gone: l.name ?? t('views.unknown') })} /> : <p key={l.key}>{t('views.gone', { name: l.name ?? t('views.unknown') })}</p>))}
      </Form>
    </Dialog>
  );
}

function Past({ v, onClose }: { v: SavedView; onClose: () => void }) {
  const t = useT('log');
  const state = useWish<ViewVersion[]>('logs.views.versions', { id: v.id });
  const back = useAction<{ id: string; version: number }>('logs.views.back', { invalidate: lists, done: (_, i) => t('views.backDone', { version: i.version }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('views.pastOf', { name: v.name })}>
      <View state={state}>
        {(l) => <List label={t('views.past')} items={l} itemKey={(x) => String(x.version)} render={(x) => (
          <div className="flex flex-wrap items-center gap-2"><span className="min-w-0 flex-1"><span className="block">{x.name}{x.text && <span className="font-mono text-small text-soft"> {x.text}</span>}</span><span className="block text-small text-soft">{x.by} · <Time at={x.at} /></span></span>
            {x.version === v.version ? <Badge tone="success">{t('views.present')}</Badge> : v.canChange && <Button small busy={back.busy} onClick={() => back.run({ id: v.id, version: x.version })}>{t('views.back')}</Button>}</div>
        )} />}
      </View>
    </Dialog>
  );
}

/** Saves what is on the screen, or changes a saved view. */
export function SaveView({ now, projects, old, onClose }: { now: Chosen; projects?: { id: string; name: string }[]; old?: SavedView; onClose: () => void }) {
  const t = useT('log');
  const [name, setName] = useState(old?.name ?? '');
  const [about, setAbout] = useState(old?.description ?? '');
  const [project, setProject] = useState(old?.project ?? '');
  const [home, setHome] = useState(old?.home ?? false);
  const [text, setText] = useState(now.text);
  const choices = projects ?? (old?.project ? [{ id: old.project, name: old.projectName ?? old.project }] : []);
  const save = useAction<ViewSpec & { id?: string; project: string; home: boolean }, SavedView>('logs.views.save', { faults: 'inline', invalidate: lists, done: (v) => t('views.saved', { name: v.name }), onDone: onClose });
  return (
    <Dialog open sticky onClose={onClose} title={t(old ? 'views.edit' : 'views.save')} description={t('views.saveBody')}>
      <Form submit={t('views.saveGo')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ ...(old && { id: old.id }), name: name.trim(), description: about.trim(), project, home: home && !!project, sources: now.sources, text: text.trim(), levels: now.level === 'all' ? [] : levelsOf(now.level), columns: now.columns, last: now.last, live: !now.find })}>
        {(now.from || now.to) && <Notice>{t('views.relative')}</Notice>}
        <Field label={t('views.name')} required><TextInput autoFocus value={name} onChange={setName} maxLength={80} /></Field>
        <Field label={t('views.about')}><TextInput value={about} onChange={setAbout} maxLength={500} /></Field>
        {old && !old.live && <Field label={t('query')}><TextInput mono value={text} onChange={setText} /></Field>}
        <Field label={t('views.for')} hint={t('views.forHint')}><Select value={project} onChange={setProject} options={[{ value: '', label: t('views.me') }, ...choices.map((p) => ({ value: p.id, label: p.name }))]} /></Field>
        {project && <Checkbox checked={home} onChange={setHome} label={t('views.home')} />}
      </Form>
    </Dialog>
  );
}
