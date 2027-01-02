import { Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { download, notify, openApp, saveText, useAction, useWish } from '@/sdk';
import type { ScreenHandle, ShellInfo } from '@/shared/terminal';
import { Button, Choice, CodeBlock, CopyButton, Dialog, DialogView, Field, Form, List, Select, TextInput, Time, View } from '@/ui';

export interface Share { id: string; title: string; project?: string; by: string; mine: boolean; madeAt: string; until: string; text?: string }
type What = 'selection' | 'last' | 'all';
type As = 'text' | 'colours' | 'link';
const linkOf = (id: string) => `${location.origin}/#/terminal?share=${encodeURIComponent(id)}`;

/** Saves output as a file on the server or the computer, or as a link for colleagues (TRM-05). */
export function SaveOutput({ info, home, text, onClose }: { info: ShellInfo; home?: string; text: ScreenHandle['text']; onClose: () => void }) {
  const t = useT('trm');
  const [parts] = useState(() => ({ selection: text('selection'), last: text('last') }));
  const [what, setWhat] = useState<What>(parts.selection ? 'selection' : parts.last ? 'last' : 'all');
  const [as, setAs] = useState<As>('text');
  const [where, setWhere] = useState<'server' | 'computer'>('server');
  const stamp = new Date().toISOString().slice(0, 16).replace(/[:T]/g, '-');
  const [name, setName] = useState(`${info.program.replace(/[^\w.-]/g, '') || 'shell'}-${stamp}.txt`);
  const [folder, setFolder] = useState(info.remote ? home ?? '' : info.folder);
  const [checking, setChecking] = useState<string | null>(null);
  const save = useAction<Record<string, unknown>, { path: string; size: number }>('terminal.save', {
    faults: 'inline',
    onDone: (o) => {
      onClose();
      notify({ tone: 'success', text: t('save.done', { path: o.path }), action: { label: t('save.show'), run: () => openApp('files', { path: o.path.slice(0, o.path.lastIndexOf('/')) || '/', show: o.path.slice(o.path.lastIndexOf('/') + 1) }) } });
    },
  });
  const picked = () => (what === 'all' ? text('all') : parts[what])?.text ?? '';
  if (checking !== null) return <Link text={checking} onBack={() => setChecking(null)} onClose={onClose} />;
  return (
    <Dialog open onClose={onClose} title={t('save.title')}>
      <Form submit={t(as === 'link' ? 'save.check' : 'save.verb')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => {
        if (as === 'link') return setChecking(picked());
        const colours = as === 'colours';
        if (where === 'server') return save.run({ id: info.id, name: name.trim(), folder: folder.trim() || undefined, ...(colours ? { colours } : {}), ...(what === 'all' ? {} : { text: picked() }) });
        // Everything comes from the server, because it keeps more than this window.
        if (what === 'all') download('terminal.output', { id: info.id, colours });
        else saveText(name.trim(), picked());
        return onClose();
      }}>
        <Field label={t('save.what')} required>
          <Select<What> value={what} onChange={(v) => { setWhat(v); if (v !== 'all' && as === 'colours') setAs('text'); }} options={[
            { value: 'selection', label: t('save.selection'), disabledReason: parts.selection ? undefined : t('menu.nothingSelected') },
            { value: 'last', label: t('save.last'), hint: parts.last?.command?.slice(0, 80), disabledReason: parts.last ? undefined : t('save.noLast') },
            { value: 'all', label: t('save.all') },
          ]} />
        </Field>
        <Field label={t('save.as')} required>
          <Select<As> value={as} onChange={setAs} options={[
            { value: 'text', label: t('save.text') },
            { value: 'colours', label: t('save.colours'), disabledReason: what === 'all' ? undefined : t('save.coloursAll') },
            { value: 'link', label: t('save.link'), hint: t('save.linkHint') },
          ]} />
        </Field>
        {as !== 'link' && (
          <>
            <Choice<'server' | 'computer'> label={t('save.where')} value={where} onChange={setWhere} options={[{ value: 'server', label: t('save.server') }, { value: 'computer', label: t('save.computer') }]} />
            {where === 'server' && <Field label={t('save.folder')} required><TextInput mono value={folder} onChange={setFolder} /></Field>}
            {(where === 'server' || what !== 'all') && <Field label={t('save.name')} required><TextInput mono value={name} onChange={setName} maxLength={200} /></Field>}
          </>
        )}
      </Form>
    </Dialog>
  );
}

/** Likely secrets are covered by the server and shown, before a link exists. */
function Link({ text, onBack, onClose }: { text: string; onBack: () => void; onClose: () => void }) {
  const t = useT('trm');
  const [seen, setSeen] = useState<{ text: string; covered: number } | null>(null);
  const cover = useAction<{ text: string }, { text: string; covered: number }>('terminal.cover', { faults: 'inline', onDone: setSeen });
  const [title, setTitle] = useState('');
  const [hours, setHours] = useState('24');
  const [project, setProject] = useState('');
  const [made, setMade] = useState<Share | null>(null);
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const share = useAction<Record<string, unknown>, Share>('terminal.share', { faults: 'inline', invalidate: 'terminal.shares', onDone: setMade });
  const run = cover.run;
  useEffect(() => void run({ text }), [run, text]);
  if (made) {
    return (
      <Dialog open onClose={onClose} title={t('share.made')} description={t(made.project ? 'share.madeProject' : 'share.madeTeam')} footer={<Button variant="primary" onClick={onClose}>{t('end.close')}</Button>}>
        <div className="flex flex-wrap items-center gap-2"><code className="min-w-0 flex-1 rounded-sm bg-sunken px-2 py-1 [overflow-wrap:anywhere]">{linkOf(made.id)}</code><CopyButton text={linkOf(made.id)} label={t('share.copy')} /></div>
      </Dialog>
    );
  }
  return (
    <Dialog open onClose={onClose} size="large" title={t('share.title')} description={t('share.about')}>
      <DialogView state={{ data: seen ?? undefined, fault: seen ? null : cover.fault, loading: !seen && !cover.fault, retry: () => void run({ text }) }}>
        {(s) => (
          <Form submit={t('share.verb')} busy={share.busy} fault={share.fault} cancel={t('share.back')} onCancel={onBack}
            onSubmit={() => share.run({ title: title.trim(), text, hours: Number(hours), project: project || undefined })}>
            <p role="status">{s.covered ? t('share.covered', { count: s.covered }) : t('share.nothing')}</p>
            <CodeBlock label={t('share.preview')} text={s.text} maxHeight="14rem" />
            <Field label={t('share.name')} required><TextInput value={title} onChange={setTitle} maxLength={60} autoFocus /></Field>
            <Field label={t('share.hours')} required><Select value={hours} onChange={setHours} options={['1', '24', '168', '720'].map((h) => ({ value: h, label: t(`share.for${h}`) }))} /></Field>
            <Field label={t('share.who')} required><Select value={project} onChange={setProject} options={[{ value: '', label: t('share.team') }, ...(projects.data?.projects ?? []).map((p) => ({ value: p.id, label: p.name }))]} /></Field>
          </Form>
        )}
      </DialogView>
    </Dialog>
  );
}

/** What a colleague sees behind a link. */
export function Shared({ id, onClose }: { id: string; onClose: () => void }) {
  const t = useT('trm');
  const share = useWish<Share>('terminal.shared', { id });
  return (
    <Dialog open onClose={onClose} size="large" title={share.data?.title ?? t('share.shown')} description={share.data && t('share.from', { name: share.data.by || t('share.someone') })}>
      <DialogView state={share}>
        {(s) => (
          <div className="flex flex-col gap-2">
            <p className="text-soft">{t('share.until')} <Time at={s.until} as="dateTime" /></p>
            <CodeBlock label={s.title} text={s.text ?? ''} maxHeight="60dvh" />
          </div>
        )}
      </DialogView>
    </Dialog>
  );
}

/** The links of this person, to take them back. */
export function Shares({ onClose }: { onClose: () => void }) {
  const t = useT('trm');
  const list = useWish<Share[]>('terminal.shares', {});
  const back = useAction<{ id: string }>('terminal.unshare', { invalidate: ['terminal.shares', 'terminal.shared'], done: () => t('share.ended') });
  return (
    <Dialog open onClose={onClose} title={t('share.list')}>
      <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('share.none'), body: t('share.noneBody') }}>
        {(l) => (
          <List label={t('share.list')} items={l} itemKey={(s) => s.id} render={(s) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-0 flex-1"><span className="block truncate">{s.title}</span><span className="block text-small text-soft">{t('share.until')} <Time at={s.until} as="dateTime" /></span></span>
              <CopyButton text={linkOf(s.id)} label={t('share.copyNamed', { name: s.title })} />
              <Button small icon={Trash2} busy={back.busy} aria-label={t('share.endNamed', { name: s.title })} onClick={() => void back.run({ id: s.id })}>{t('share.end')}</Button>
            </span>
          )} />
        )}
      </View>
    </Dialog>
  );
}
