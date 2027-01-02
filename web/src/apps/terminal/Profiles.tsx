import { History, Pencil, Pin, Play, Plus, SlidersHorizontal, Trash2, X } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, pinObject, useAction, useUnsaved, useWish, type Fault } from '@/sdk';
import { fontOf, themeNow, type Look, type ShellInfo, type TerminalChoices } from '@/shared/terminal';
import { Badge, Button, Choice, CodeBlock, Dialog, DialogView, Field, Form, IconButton, KeyValue, List, Menu, NumberInput, Notice, Select, TextInput, Time, View } from '@/ui';

interface Body { folder?: string; shell?: string; env: { name: string; value: string }[]; start?: string; snippet?: string }
export interface Profile extends Body { id: string; name: string; project?: string; mine: boolean; by: string; version: number; at: string; look: Look }
type Draft = Body & { id?: string; name: string; project?: string; look: Look };
type Page = { is: 'list' } | { is: 'edit'; draft: Draft } | { is: 'look'; p: Profile } | { is: 'versions'; p: Profile };

export const useProfiles = () => useWish<Profile[]>('terminal.profiles', {}, { keep: true });

/** Named starting points (TRM-13). What is shared belongs to a project, the look always to the person. */
export function Profiles({ choices, info, create, onOpen, onClose }: { choices?: TerminalChoices; info?: ShellInfo; create?: boolean; onOpen: (id: string) => void; onClose: () => void }) {
  const t = useT('trm');
  // From the current shell, if there is one.
  const fresh = (): Page => ({ is: 'edit', draft: { name: '', folder: info?.remote ? undefined : info?.folder, project: undefined, shell: info && info.shell !== choices?.shell ? info.shell : undefined, env: [], look: {} } });
  const [page, setPage] = useState<Page>(create ? fresh : { is: 'list' });
  const list = useProfiles();
  const remove = useAction<{ id: string; name: string }>('terminal.profile.remove', {
    invalidate: 'terminal.profiles', done: (_, i) => t('arrange.removed', { name: i.name }), undo: (_, i) => ({ action: 'terminal.profile.return', input: { id: i.id } }),
  });
  const back = () => setPage({ is: 'list' });
  if (page.is === 'edit') return <Edit draft={page.draft} choices={choices} onDone={back} />;
  if (page.is === 'look') return <LookDialog p={page.p} onDone={back} />;
  if (page.is === 'versions') return <Versions p={page.p} onDone={back} />;
  return (
    <Dialog open onClose={onClose} title={t('profile.title')} description={t('profile.about')} footer={<Button icon={Plus} onClick={() => setPage(fresh())}>{t(info ? 'profile.fromShell' : 'profile.new')}</Button>}>
      <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('profile.none'), body: t('profile.noneBody') }}>
        {(l) => (
          <List label={t('profile.title')} items={l} itemKey={(p) => p.id} render={(p) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-40 flex-1">
                <span className="flex items-center gap-2"><span className="truncate font-semibold">{p.name}</span>{p.project && <Badge>{p.mine ? t('profile.shared') : t('profile.by', { name: p.by })}</Badge>}</span>
                <span className="block truncate font-mono text-small text-soft">{[p.folder || '~', p.start].filter(Boolean).join(' · ')}</span>
              </span>
              <Button small variant="primary" icon={Play} aria-label={t('far.openNamed', { name: p.name })} onClick={() => onOpen(p.id)}>{t('arrange.open')}</Button>
              <Menu label={t('profile.more', { name: p.name })} align="end" trigger={<Button small>{t('past.more')}</Button>} items={[
                ...(p.mine ? [{ label: t('profile.edit'), icon: Pencil, run: () => setPage({ is: 'edit', draft: p }) }] : []),
                { label: t('profile.look'), icon: SlidersHorizontal, run: () => setPage({ is: 'look', p }) },
                { label: t('profile.pin'), icon: Pin, run: () => pinObject({ kind: 'terminal-profile', id: p.id, name: p.name }) },
                ...(p.mine ? [
                  { label: t('profile.versions'), icon: History, run: () => setPage({ is: 'versions', p }) },
                  { label: t('arrange.remove'), icon: Trash2, danger: true, run: () => remove.run({ id: p.id, name: p.name }) },
                ] : []),
              ]} />
            </span>
          )} />
        )}
      </View>
    </Dialog>
  );
}

/** What a shell writes; only the last line is a sentence. */
const SAMPLE = ['nova@server', ':~/shop', '$ ls -l\n42 README.md => != >= 0O 1lI\n', 'error:'];

function LookFields({ look: l, set }: { look: Look; set: (l: Look) => void }) {
  const t = useT('trm');
  const c = themeNow(l.colours);
  return (
    <>
      <div className="flex flex-wrap gap-3">
        <div className="min-w-40 flex-1"><Field label={t('profile.font')} required><Select value={l.font ?? ''} onChange={(font) => set({ ...l, font })} options={['', 'atkinson', 'symbols', 'system'].map((f) => ({ value: f, label: t(`profile.fonts.${f || 'theme'}`), hint: f === 'symbols' ? t('profile.symbolsHint') : undefined }))} /></Field></div>
        <div className="min-w-40 flex-1"><Field label={t('profile.colours')} required><Select value={l.colours ?? ''} onChange={(colours) => set({ ...l, colours })} options={['', 'dark', 'light', 'warm', 'contrast'].map((f) => ({ value: f, label: t(`profile.palettes.${f || 'theme'}`) }))} /></Field></div>
      </div>
      <div className="flex flex-wrap gap-3">
        <div className="min-w-40 flex-1"><Field label={t('settings.size')} hint={t('profile.sizeHint')}><NumberInput value={l.size || null} min={8} max={32} unit={t('settings.pixels')} onChange={(v) => set({ ...l, size: v ?? 0 })} /></Field></div>
        <div className="min-w-40 flex-1"><Field label={t('profile.lines')} hint={t('profile.linesHint')}><NumberInput value={l.lines || null} min={1000} max={100_000} step={1000} onChange={(v) => set({ ...l, lines: v ?? 0 })} /></Field></div>
      </div>
      <pre aria-label={t('profile.preview')} className="overflow-hidden rounded-md border border-line p-3" style={{ background: c.background, color: c.foreground, fontFamily: fontOf(l.font), fontSize: l.size || 14 }}>
        <span style={{ color: c.green }}>{SAMPLE[0]}</span><span style={{ color: c.blue }}>{SAMPLE[1]}</span>{SAMPLE[2]}<span style={{ color: c.red }}>{SAMPLE[3]}</span> {t('profile.sample')}
      </pre>
    </>
  );
}

function LookDialog({ p, onDone }: { p: Profile; onDone: () => void }) {
  const t = useT('trm');
  const [look, setLook] = useState(p.look);
  const save = useAction<{ id: string; look: Look }>('terminal.profile.look', { faults: 'inline', invalidate: 'terminal.profiles', onDone });
  return (
    <Dialog open onClose={onDone} title={t('profile.lookOf', { name: p.name })} description={t('profile.lookAbout')}>
      <Form submit={t('profile.lookVerb')} busy={save.busy} fault={save.fault} onCancel={onDone} onSubmit={() => save.run({ id: p.id, look })}><LookFields look={look} set={setLook} /></Form>
    </Dialog>
  );
}

function Edit({ draft, choices, onDone }: { draft: Draft; choices?: TerminalChoices; onDone: () => void }) {
  const t = useT('trm');
  const [d, setD] = useState(draft);
  const [kind, setKind] = useState<'none' | 'command' | 'snippet'>(draft.snippet ? 'snippet' : draft.start ? 'command' : 'none');
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const snippets = useWish<{ snippets: { id: string; name: string }[] }>('snippets.list', {}, { enabled: can('runbooks.run') });
  const save = useAction<Draft, Profile>('terminal.profile.save', { faults: 'inline', invalidate: 'terminal.profiles', done: (p) => t('arrange.saved', { name: p.name }), onDone });
  const set = (x: Partial<Draft>) => setD((o) => ({ ...o, ...x }));
  const variable = (i: number, x: Partial<{ name: string; value: string }>) => set({ env: d.env.map((v, n) => (n === i ? { ...v, ...x } : v)) });
  useUnsaved(JSON.stringify(d) === JSON.stringify(draft) ? null : { name: d.name || t('profile.new') });
  return (
    <Dialog open onClose={onDone} sticky size="large" title={t(draft.id ? 'profile.edit' : 'profile.new')}>
      <Form submit={t('profile.verb')} busy={save.busy} fault={save.fault} onCancel={onDone} onSubmit={() => save.run({
        id: d.id, name: d.name.trim(), project: d.project || undefined, folder: d.folder?.trim() || undefined, shell: d.shell || undefined, env: d.env.filter((v) => v.name.trim()), look: d.look,
        start: kind === 'command' ? d.start?.trim() || undefined : undefined, snippet: kind === 'snippet' ? d.snippet : undefined,
      })}>
        <Field label={t('arrange.name')} required hint={t('profile.nameHint')}><TextInput value={d.name} onChange={(name) => set({ name })} maxLength={60} autoFocus /></Field>
        <Field label={t('open.folder')} hint={t('open.folderHint')}><TextInput mono value={d.folder ?? ''} onChange={(folder) => set({ folder })} /></Field>
        {choices && choices.shells.length > 1 && <Field label={t('open.shell')} required><Select value={d.shell ?? ''} onChange={(shell) => set({ shell })} options={[{ value: '', label: t('open.own') }, ...choices.shells.map((s) => ({ value: s, label: s }))]} /></Field>}
        <Choice<'none' | 'command' | 'snippet'> label={t('profile.start')} value={kind} onChange={setKind} options={[
          { value: 'none', label: t('profile.startNone') }, { value: 'command', label: t('profile.startCommand') },
          ...(snippets.data?.snippets.length ? [{ value: 'snippet' as const, label: t('profile.startSnippet'), hint: t('profile.startSnippetHint') }] : []),
        ]} />
        {kind === 'command' && <Field label={t('past.command')} required><TextInput mono value={d.start ?? ''} onChange={(start) => set({ start })} maxLength={4000} /></Field>}
        {kind === 'snippet' && <Field label={t('profile.startSnippet')} required><Select value={d.snippet ?? ''} onChange={(snippet) => set({ snippet })} options={(snippets.data?.snippets ?? []).map((s) => ({ value: s.id, label: s.name }))} /></Field>}
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 font-semibold">{t('profile.env')}</legend>
          <p className="text-small text-soft">{t('profile.envHint')}</p>
          {d.env.map((v, i) => (
            <div key={i} className="flex items-center gap-2">
              <TextInput mono label={t('profile.envName', { n: i + 1 })} value={v.name} onChange={(name) => variable(i, { name })} />
              <TextInput mono label={t('profile.envValue', { n: i + 1 })} value={v.value} onChange={(value) => variable(i, { value })} />
              <IconButton icon={X} label={t('profile.envDrop', { n: i + 1 })} onClick={() => set({ env: d.env.filter((_, n) => n !== i) })} />
            </div>
          ))}
          <div><Button small icon={Plus} onClick={() => set({ env: [...d.env, { name: '', value: '' }] })}>{t('profile.envAdd')}</Button></div>
        </fieldset>
        <Field label={t('profile.share')} required hint={t('profile.shareHint')}><Select value={d.project ?? ''} onChange={(project) => set({ project })} options={[{ value: '', label: t('profile.onlyMe') }, ...(projects.data?.projects ?? []).map((p) => ({ value: p.id, label: p.name }))]} /></Field>
        <LookFields look={d.look} set={(look) => set({ look })} />
      </Form>
    </Dialog>
  );
}

function Versions({ p, onDone }: { p: Profile; onDone: () => void }) {
  const t = useT('trm');
  const list = useWish<(Body & { version: number; name: string; at: string })[]>('terminal.profile.versions', { id: p.id });
  const back = useAction<{ id: string; version: number }, Profile>('terminal.profile.restore', { invalidate: ['terminal.profiles', 'terminal.profile.versions'], done: (_, i) => t('profile.restored', { version: i.version }), onDone });
  return (
    <Dialog open onClose={onDone} title={t('profile.versionsOf', { name: p.name })}>
      <DialogView state={list}>
        {(l) => (
          <List label={t('profile.versions')} items={l} itemKey={(v) => String(v.version)} render={(v) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-40 flex-1"><span className="block truncate">{t('profile.version', { version: v.version, name: v.name })} · <Time at={v.at} /></span><span className="block truncate font-mono text-small text-soft">{[v.folder || '~', v.start].filter(Boolean).join(' · ')}</span></span>
              {v.version === p.version ? <Badge tone="info">{t('profile.now')}</Badge> : <Button small busy={back.busy} aria-label={t('profile.restoreNamed', { version: v.version })} onClick={() => void back.run({ id: p.id, version: v.version })}>{t('profile.restore')}</Button>}
            </span>
          )} />
        )}
      </DialogView>
    </Dialog>
  );
}

/** What somebody else has written is shown before it runs under this account for the first time. */
export function LookFirst({ fault: f, busy, onRun, onClose }: { fault: Fault; busy: boolean; onRun: (seen: string) => void; onClose: () => void }) {
  const t = useT('trm');
  const d = (f.data ?? {}) as { seen?: string; start?: string; env?: { name: string; value: string }[]; shell?: string; name?: string };
  return (
    <Dialog open onClose={onClose} title={t('profile.firstTitle', { name: d.name ?? '' })} footer={<><Button onClick={onClose}>{t('root.keep')}</Button><Button variant="primary" busy={busy} onClick={() => onRun(d.seen ?? '')}>{t('profile.firstVerb')}</Button></>}>
      <div className="flex flex-col gap-3">
        <Notice tone="warning" title={f.message}>{f.next}</Notice>
        {d.start && <CodeBlock label={t('profile.start')} text={d.start} wrap />}
        {(d.shell || !!d.env?.length) && <KeyValue items={[...(d.shell ? [{ label: t('open.shell'), value: d.shell }] : []), ...(d.env ?? []).map((v) => ({ label: v.name, value: v.value }))]} />}
      </div>
    </Dialog>
  );
}
