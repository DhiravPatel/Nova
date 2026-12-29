import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, notifyFault, toFault, useAction, useWish, wish, type NovaFault } from '@/sdk';
import { Button, Combobox, Dialog, Field, Form, List, Select, Switch, Time, View, type Option } from '@/ui';
import { findDrafts, type FoundDraft } from './docs.ts';
import { local } from './local.ts';
import { baseName, folderOf, join, shown, type EditorPrefs, type Entry } from './types.ts';

export interface FileStart { dir?: string; name?: string; text?: string }

/** A path with suggestions from the server. Folders end with a stroke. */
function PathInput({ value, onChange, folders }: { value: string; onChange: (v: string) => void; folders?: boolean }) {
  const dir = value.slice(0, value.lastIndexOf('/') + 1) || '/';
  const tree = useWish<{ entries: Entry[] }>('editor.tree', { path: dir === '/' ? '/' : dir.replace(/\/+$/, '') }, { keep: true, enabled: value.startsWith('/') });
  const options = useMemo<Option[]>(() => (tree.data?.entries ?? []).filter((e) => !e.special && (!folders || e.folder)).map((e) => {
    const p = join(dir.length > 1 ? dir.replace(/\/+$/, '') : '/', e.name) + (e.folder ? '/' : '');
    return { value: p, label: shown(p) };
  }), [tree.data, dir, folders]);
  return <Combobox mono autoFocus value={value} onChange={onChange} options={options} />;
}
/** Where the person begins: the folder that is open, or the home folder. */
function useStartFolder(given: string | null | undefined): [string, (v: string) => void] {
  const [v, set] = useState(given ? `${given === '/' ? '' : given}/` : '');
  useEffect(() => {
    if (given) return;
    void wish<{ path: string }>('editor.tree', { path: '' }).then((o) => set((old) => old || `${o.path}/`), () => set((old) => old || '/'));
  }, [given]);
  return [v, set];
}
const tidyPath = (p: string) => (p.trim().length > 1 ? p.trim().replace(/\/+$/, '') : p.trim());
const absolute = (t: ReturnType<typeof useT>, p: string) => (p.trim().startsWith('/') ? null : t('path.absolute'));

export function OpenDialog({ folder, onFile, onFolder, onClose }: { folder: string | null; onFile: (p: string) => void; onFolder: (p: string) => void; onClose: () => void }) {
  const t = useT('edt');
  const [path, setPath] = useStartFolder(folder);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const open = async () => {
    const p = tidyPath(path);
    setBusy(true);
    setFault(null);
    try {
      // The server says whether it is a folder; nobody has to choose.
      const list = p === '/' ? null : await wish<{ entries: Entry[] }>('editor.tree', { path: folderOf(p) });
      const e = list?.entries.find((x) => join(folderOf(p), x.name) === p);
      if (p === '/' || e?.folder) onFolder(p);
      else onFile(p);
    } catch (e) {
      setFault(toFault(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onClose={onClose} title={t('open.title')}>
      <Form submit={t('open.verb')} busy={busy} fault={fault} onCancel={onClose} onSubmit={open}>
        <Field label={t('open.path')} hint={t('open.hint')} required check={() => absolute(t, path)}><PathInput value={path} onChange={setPath} /></Field>
      </Form>
    </Dialog>
  );
}

export function NewFile({ start, folder, onCreate, onClose }: { start: FileStart | null; folder: string | null; onCreate: (path: string, text: string) => void; onClose: () => void }) {
  const t = useT('edt');
  const [dir, setPath] = useStartFolder(folder);
  const [typed, setTyped] = useState(false);
  const path = typed || !start?.name ? dir : dir + start.name;
  const set = (v: string) => { setTyped(true); setPath(v); };
  return (
    <Dialog open onClose={onClose} title={start?.text !== undefined ? t('new.dropped', { name: start.name ?? '' }) : t('new.title')} description={t('new.about')}>
      <Form submit={t('new.verb')} onCancel={onClose} onSubmit={() => onCreate(tidyPath(path), start?.text ?? '')}>
        <Field label={t('open.path')} required check={() => absolute(t, path) ?? (path.trim().endsWith('/') ? t('path.name') : null)}><PathInput value={path} onChange={set} folders /></Field>
      </Form>
    </Dialog>
  );
}

export function SaveAs({ path: old, onSave, onClose }: { path: string; onSave: (to: string) => Promise<void>; onClose: () => void }) {
  const t = useT('edt');
  const [path, setPath] = useState(old);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const save = async () => {
    setBusy(true);
    setFault(null);
    try {
      await onSave(tidyPath(path));
    } catch (e) {
      setFault(toFault(e));
      setBusy(false);
    }
  };
  return (
    <Dialog open onClose={onClose} title={t('as.title')}>
      <Form submit={t('as.verb')} busy={busy} fault={fault} onCancel={onClose} onSubmit={save}>
        <Field label={t('open.path')} required check={() => absolute(t, path) ?? (path.trim().endsWith('/') ? t('path.name') : tidyPath(path) === old ? t('as.same') : null)}><PathInput value={path} onChange={setPath} /></Field>
      </Form>
    </Dialog>
  );
}

const PICKED = '\0';
/** Jumps to a file of the project. "app.ts:12" goes to a line. */
export function QuickOpen({ root, onOpen, onClose }: { root: string; onOpen: (path: string, line?: number) => void; onClose: () => void }) {
  const t = useT('edt');
  const [text, setText] = useState('');
  const files = useWish<{ files: string[]; partial?: boolean; left: number }>('editor.files', { path: root }, { keep: true });
  const [, name, line] = /^(.*?)(?::(\d+))?$/.exec(text)!;
  const list = useMemo(() => {
    const words = (name ?? '').toLowerCase().split(/\s+/).filter(Boolean);
    const score = (f: string) => (baseName(f).toLowerCase().startsWith(words[0] ?? '') ? 0 : baseName(f).toLowerCase().includes(words[0] ?? '') ? 1 : 2);
    return (files.data?.files ?? []).filter((f) => words.every((w) => f.toLowerCase().includes(w))).map((f) => [score(f), f.length, f] as const).sort((a, b) => a[0] - b[0] || a[1] - b[1]).slice(0, 100).map((x) => x[2]);
  }, [files.data, name]);
  const go = (f: string | undefined) => f && onOpen(join(root, f), line ? Number(line) : undefined);
  return (
    <Dialog open onClose={onClose} title={t('quick.title')}>
      <Form submit={t('quick.verb')} onCancel={onClose} onSubmit={() => go(list[0])}>
        <Field label={t('quick.name')} required check={() => (text && files.data && !list.length ? t('quick.none') : null)}
          hint={files.data ? [t('quick.hint'), files.data.left ? t('quick.left', { count: files.data.left }) : '', files.data.partial ? t('quick.partial') : ''].filter(Boolean).join(' ') : t('quick.reading')}>
          <Combobox mono autoFocus value={text} onChange={(v) => (v.endsWith(PICKED) ? go(v.slice(0, -1)) : setText(v))} options={list.map((f) => ({ value: f + PICKED, label: shown(f) }))} />
        </Field>
      </Form>
    </Dialog>
  );
}

export function DraftList({ person, opened, onOpen, onClose }: { person: string; opened: string[]; onOpen: (d: FoundDraft) => void; onClose: () => void }) {
  const t = useT('edt');
  const [list, setList] = useState<FoundDraft[] | undefined>();
  const load = () => void findDrafts(person).then(setList);
  useEffect(load, [person]);
  const discard = async (d: FoundDraft) => {
    await local.drop(d.id);
    await wish('editor.draft.discard', { id: d.id }).catch((e: unknown) => toFault(e).code !== 'NOT-FOUND' && notifyFault(e));
    load();
  };
  const back = (d: FoundDraft) => wish('editor.draft.restore', { id: d.id }).then(load, notifyFault);
  return (
    <Dialog open onClose={onClose} size="large" title={t('draft.title')} description={t('draft.about')}>
      <View state={{ data: list, fault: null, loading: !list }} isEmpty={(l) => !l.length} empty={{ title: t('draft.none'), body: t('draft.noneBody') }}>
        {(l) => (
          <List label={t('draft.title')} items={l} itemKey={(d) => d.id} render={(d) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-0 flex-1 basis-48"><span className="block truncate font-semibold">{baseName(d.path)}</span><span className="block truncate font-mono text-small text-soft">{shown(folderOf(d.path))}</span></span>
              <span className="text-small text-soft">{format.bytes(d.size ?? d.text?.length ?? 0)}, {d.discardedAt ? <>{t('draft.wasDiscarded')} <Time at={d.discardedAt} /></> : <Time at={d.rev} />}</span>
              {d.discardedAt ? <Button small onClick={() => void back(d)}>{t('draft.restore')}</Button>
                : opened.includes(d.path) ? <span className="text-small">{t('draft.isOpen')}</span>
                  : <><Button small onClick={() => onOpen(d)}>{t('draft.open')}</Button><Button small variant="quiet" onClick={() => void discard(d)}>{t('draft.discard')}</Button></>}
            </span>
          )} />
        )}
      </View>
    </Dialog>
  );
}

export function EditorSettings({ prefs, onPrefs, reader, onReader, onClose }: { prefs?: EditorPrefs; onPrefs: (p: EditorPrefs) => void; reader: boolean; onReader: (v: boolean) => void; onClose: () => void }) {
  const t = useT('edt');
  const set = useAction<Partial<EditorPrefs>, EditorPrefs>('editor.setPrefs', { onDone: onPrefs });
  return (
    <Dialog open onClose={onClose} title={t('settings.title')}>
      <div className="flex flex-col gap-4">
        {prefs && <>
          <Field label={t('settings.saving')} hint={t('settings.savingHint')} required>
            <Select value={prefs.automaticSaving} onChange={(v) => void set.run({ automaticSaving: v })} options={(['off', 'after-pause', 'when-leaving'] as const).map((v) => ({ value: v, label: t(`settings.saving-${v}`) }))} />
          </Field>
          <Field label={t('settings.tidy')} hint={t('settings.tidyHint')} required>
            <Select value={prefs.tidy} onChange={(v) => void set.run({ tidy: v })} options={(['project', 'on', 'off'] as const).map((v) => ({ value: v, label: t(`settings.tidy-${v}`) }))} />
          </Field>
        </>}
        <Switch checked={reader} onChange={onReader} label={t('settings.reader')} hint={t('settings.readerHint')} />
      </div>
    </Dialog>
  );
}
