import { EyeOff, FileWarning, FolderGit2, SquarePen, Undo2, UserRoundSearch } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, toFault, useAction, useDraft, useWindow, useWish, wish, notifyFault, type WishState } from '@/sdk';
import { baseName, display, folderOf } from '@/shared/names';
import { Badge, Button, Checkbox, Disclosure, Empty, FaultNotice, Form, Field, IconButton, Notice, Split, Table, TextArea, TextInput, View, type MenuItem } from '@/ui';
import { AuthorDialog } from './dialogs.tsx';
import { allLines, DiffView } from './DiffView.tsx';
import type { Diff, FileChange, Finding, Lines, Pick, Recorded, Status, Where } from './types.ts';

const tone = { modified: 'info', added: 'success', new: 'success', deleted: 'danger', moved: 'info', conflict: 'danger', type: 'warning', mode: 'neutral' } as const;

export function Changes({ where, status }: { where: Where; status: WishState<Status> }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const [off, setOff] = useState<ReadonlySet<string>>(new Set()); // files that stay out of the commit
  const [lines, setLines] = useState<Readonly<Record<string, Lines>>>({});
  const s = status.data;
  const init = useNoRepository(where, status);
  const file = s?.files.find((f) => f.path === params.file);
  const refresh = { invalidate: ['git.status', 'git.diff', 'git.points'] };
  const discard = useAction<Where & { files: Pick[] }, { point: string; files: number }>('git.discard', {
    ...refresh, done: (o) => t('discard.done', { count: o.files }), undo: (o) => ({ action: 'git.restore', input: { ...where, point: o.point } }),
  });
  const ignore = useAction<Where & { path: string; folder?: boolean }>('git.ignore', { ...refresh, done: (_, i) => t('ignore.done', { name: display(i.path) }) });
  const modes = useAction<Where>('git.ignore.modes', refresh);
  if (init) return init;
  const root = s ? s.dir.replace(/\/$/, '') : '';
  const menu = (rows: FileChange[]): MenuItem[] => [
    ...(rows.length === 1 && rows[0]!.kind !== 'deleted' && !rows[0]!.module && can('files.read') ? [{ label: t('file.edit'), icon: SquarePen, run: () => openApp('editor', { path: `${root}/${rows[0]!.path}` }) }] : []),
    ...(rows.length === 1 && !['new', 'deleted'].includes(rows[0]!.kind) ? [{ label: t('origin.title'), icon: UserRoundSearch, run: () => setParams({ origin: rows[0]!.path }) }] : []),
    ...(rows.length === 1 && rows[0]!.kind === 'new' ? [{ label: t('ignore.file'), icon: EyeOff, run: () => ignore.run({ ...where, path: rows[0]!.path }) }] : []),
    { label: t('discard.verb', { count: rows.length }), icon: Undo2, danger: true, run: () => discard.run({ ...where, files: rows.map(({ path, from }) => ({ path, ...(from && { from }) })) }) },
  ];
  const picks = (s?.files ?? []).filter((f) => !off.has(f.path) && !f.module).flatMap((f): Pick[] => {
    const l = lines[f.path];
    if (l && !l.old.length && !l.new.length) return [];
    return [{ path: f.path, ...(f.from && { from: f.from }), ...(l && { part: true, ...l }) }];
  });
  return (
    <View state={status} isEmpty={(x) => x.files.length === 0 && !x.heaps.length} empty={{ title: t('changes.empty'), body: s?.subject ? t('changes.last', { subject: display(s.subject) }) : t('changes.emptyBody') }}
      tooMuch={s && s.total > s.files.length ? { shown: s.files.length, total: s.total, hint: t('changes.many') } : null}>
      {(x) => (
        <Split label={t('changes.border')} size={360} min={240} detail={!!file} narrowBelow={640}
          start={
            <div className="flex h-full min-h-0 flex-col">
              {x.heaps.map((h) => <div key={h.folder} className="p-2"><Notice tone="warning" title={t('changes.heap', { count: h.files, folder: display(h.folder) })} action={{ label: t('ignore.folder'), run: () => ignore.run({ ...where, path: h.folder, folder: true }) }} /></div>)}
              {x.modeOnly > 20 && <div className="p-2"><Notice tone="info" title={t('changes.modes', { count: x.modeOnly })} action={{ label: t('changes.modesIgnore'), run: () => modes.run(where) }} /></div>}
              <div className="min-h-32 flex-1">
                <Table label={t('tab.changes')} rows={x.files} rowKey={(f) => f.path} fileName={false} menu={menu} onOpen={(f) => setParams({ file: f.path }, { replace: true })}
                  columns={[
                    { id: 'name', header: t('file.name'), value: (f) => display(f.path), cell: (f) => (
                      <span className="flex min-w-0 items-center gap-2">
                        <Checkbox bare label={t('file.take', { name: display(f.path) })} checked={off.has(f.path) || f.module ? false : lines[f.path] ? 'mixed' : true}
                          onChange={(on) => { setOff((o) => { const n = new Set(o); if (on) n.delete(f.path); else n.add(f.path); return n; }); setLines(({ [f.path]: _, ...rest }) => rest); }} />
                        <span className="min-w-0 truncate" title={display(f.path)}>{display(baseName(f.path))} <span className="text-small text-soft">{display(folderOf(f.path))}</span></span>
                      </span>
                    ) },
                    { id: 'kind', header: t('file.kind'), value: (f) => t(`kind.${f.kind}`), cell: (f) => <Badge tone={tone[f.kind]}>{t(`kind.${f.kind}`)}</Badge>, width: 96 },
                  ]} />
              </div>
              <Commit where={where} status={x} picks={picks} all={picks.length === x.files.length && x.total === x.files.length && Object.keys(lines).length === 0} done={() => { setOff(new Set()); setLines({}); }} />
            </div>
          }
          end={file ? <FileDiff key={file.path} where={where} file={file} version={x.version} picked={off.has(file.path) ? null : lines[file.path]}
            onPick={(l, d) => { const every = allLines(d); const full = l.old.length === every.old.length && l.new.length === every.new.length; setOff((o) => { const n = new Set(o); n.delete(file.path); return n; }); setLines(({ [file.path]: _, ...rest }) => (full ? rest : { ...rest, [file.path]: l })); }}
            back={() => setParams({ file: undefined }, { replace: true })} /> : <Empty title={t('changes.choose')} />} />
      )}
    </View>
  );
}

function FileDiff({ where, file, version, picked, onPick, back }: { where: Where; file: FileChange; version: string; picked: Lines | null | undefined; onPick: (l: Lines, d: Diff) => void; back: () => void }) {
  const t = useT('git');
  const [spaces, setSpaces] = useState(false);
  const [single, setSingle] = useState(!!picked);
  const input = { ...where, path: file.path, ...(file.from && { from: file.from }), ...(spaces && { ignoreSpaces: true }) };
  const diff = useWish<Diff>('git.diff', input, { on: 'file.*', keep: true });
  // The list is asked regularly; when it has changed, the difference is outdated too.
  const [seen, setSeen] = useState(version);
  if (seen !== version) { setSeen(version); diff.retry(); }
  const d = diff.data;
  const may = !!d && !d.odd && !d.binary && !d.cut && !spaces && file.kind !== 'conflict' && d.hunks.length > 0;
  const outdated = !!picked && !!d && picked.version !== d.version;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-(--pad) py-2">
        <Button small variant="quiet" onClick={back}>{t('file.back')}</Button>
        <strong className="min-w-0 flex-1 truncate font-mono text-small" title={display(file.path)}>{file.from ? `${display(file.from)} → ` : ''}{display(file.path)}</strong>
        {file.size ? <span className="text-small text-soft">{format.bytes(file.size)}</span> : null}
        {may && <Checkbox checked={single} onChange={setSingle} label={t('diff.choose')} />}
        <Checkbox checked={spaces} onChange={setSpaces} label={t('diff.spaces')} />
      </div>
      {outdated && <div className="p-2"><Notice tone="warning" title={t('diff.outdated')} action={{ label: t('diff.again'), run: () => onPick(allLines(d), d) }} /></div>}
      <div className="min-h-0 flex-1">
        <View state={diff} skeleton="text">{(x) => <DiffView diff={x} {...(single && may && !outdated && { picked: picked === null ? { old: [], new: [], version: x.version } : picked ?? allLines(x), onPick: (l: Lines) => onPick(l, x) })} />}</View>
      </div>
    </div>
  );
}

function Commit({ where, status, picks, all, done }: { where: Where; status: Status; picks: Pick[]; all: boolean; done: () => void }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const draft = useDraft(`git-message-${where.project ?? where.dir}`, '');
  const [amend, setAmend] = useState(false);
  const [skip, setSkip] = useState(false);
  const [harmless, setHarmless] = useState<string[]>([]);
  const [reason, setReason] = useState('');
  const [asking, setAsking] = useState(false);
  const [large, setLarge] = useState(false);
  const commit = useAction<Record<string, unknown>, Recorded>('git.commit', {
    faults: 'inline', invalidate: ['git.status', 'git.diff', 'git.history', 'git.news'],
    done: (o) => t('commit.done', { id: o.short, count: o.files }), undo: (o) => ({ action: 'git.commit.undo', input: { ...where, commit: o.commit } }),
    onDone: () => { draft.set(''); setAmend(false); setSkip(false); setHarmless([]); setReason(''); setLarge(false); done(); },
  });
  const send = (more: { large?: boolean } = {}) => commit.run({ ...where, message: draft.value, ...(all ? { all: true } : { files: picks }), ...(amend && { amend }), ...(skip && { skipChecks: true }), ...((large || more.large) && { large: true }), ...(harmless.length && { harmless, reason: reason.trim() }) });
  const f = commit.fault;
  const found = useMemo(() => (f?.code === 'GIT-04-E1' ? (f.data?.['findings'] as Finding[]) : []), [f]);
  const first = draft.value.split('\n')[0] ?? '';
  return (
    <div className="max-h-[70%] shrink-0 overflow-auto border-t border-line p-3">
      {found.length > 0 && (
        <div className="mb-3 flex flex-col gap-2">
          <Notice tone="danger" title={f!.message}>{t('secret.body')}</Notice>
          {found.map((x) => (
            <div key={x.mark} className="flex items-start gap-2">
              <Checkbox checked={harmless.includes(x.mark)} onChange={(on) => setHarmless((l) => (on ? [...l, x.mark] : l.filter((y) => y !== x.mark)))} label={t('secret.harmless', { place: x.line ? `${display(x.path)}:${x.line}` : display(x.path), kind: x.kind.replaceAll('-', ' ') })} />
              <IconButton small icon={FileWarning} label={t('secret.show', { name: display(x.path) })} onClick={() => setParams({ file: x.path }, { replace: true })} />
            </div>
          ))}
        </div>
      )}
      <Form submit={t(amend ? 'commit.amendGo' : 'commit.go', { count: picks.length })} busy={commit.busy} fault={found.length || f?.code === 'GIT-04-E2' ? null : f} onSubmit={() => send()}>
        {found.length > 0 && harmless.length > 0 && <Field label={t('finds.reason')} hint={t('finds.reasonHint')} required><TextInput value={reason} onChange={setReason} /></Field>}
        <Field label={t('commit.message')} hint={first.length > 72 ? t('commit.long', { count: first.length }) : undefined} required><TextArea rows={2} value={draft.value} onChange={draft.set} /></Field>
        {f?.code === 'GIT-LARGE' && <Button small onClick={() => { setLarge(true); void send({ large: true }); }}>{t('commit.largeYes')}</Button>}
        {(status.head || status.checks.length > 0) && (
          <Disclosure title={t('commit.more')}>
            <div className="flex flex-col gap-2">
              {status.head && <Checkbox checked={amend} onChange={(on) => { setAmend(on); if (on && !draft.value) draft.set(status.subject ?? ''); }} label={t('commit.amend')} hint={t('commit.amendHint')} />}
              {status.checks.length > 0 && <Checkbox checked={skip} onChange={setSkip} label={t('commit.skip')} hint={status.trusted ? t('commit.skipHint', { names: status.checks.join(', ') }) : t('commit.asleep')} />}
            </div>
          </Disclosure>
        )}
      </Form>
      {(asking || f?.code === 'GIT-04-E2') && <AuthorDialog onDone={() => send()} onClose={() => { setAsking(false); commit.clear(); }} />}
    </div>
  );
}

/** A folder without version control: one click begins. */
function useNoRepository(where: Where, status: WishState<Status>) {
  const t = useT('git');
  if (status.data || !status.fault) return null;
  if (status.fault.code === 'GIT-NOT-TRUSTED') return <div className="p-(--pad)"><FaultNotice fault={status.fault} retry={status.retry} /></div>;
  if (status.fault.code !== 'GIT-NO-REPOSITORY') return null;
  const init = async () => {
    try {
      await wish('git.init', where);
      status.retry();
    } catch (e) {
      notifyFault(toFault(e));
    }
  };
  return <Empty icon={FolderGit2} title={t('init.title')} body={t('init.body')} action={{ label: t('init.go'), run: init }} />;
}
