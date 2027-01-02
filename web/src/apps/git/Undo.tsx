import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Dialog, Field, Form, Notice, TextArea, Time, View } from '@/ui';
import { AuthorDialog } from './dialogs.tsx';
import type { Former, UndoLook, What, Where } from './types.ts';

interface Undone { way: string; point?: string; commit?: string; files: number; open: number }

/** Says in plain words what will happen, and which files change, before anything is undone. */
export function UndoDialog({ where, what, commit, path, onClose }: { where: Where; what: What; commit?: string; path?: string; onClose: () => void }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const input = { ...where, what, ...(commit && { commit }), ...(path && { path }) };
  const look = useWish<UndoLook>('git.undo.look', input);
  const [message, setMessage] = useState<string>();
  const go = useAction<Record<string, unknown>, Undone>('git.undo', {
    faults: 'inline', invalidate: ['git.status', 'git.history', 'git.diff', 'git.points', 'git.formers', 'git.news'],
    done: (o) => t(o.open ? 'undo.open' : 'undo.done', { count: o.open }), undo: (o) => (o.point ? { action: 'git.restore', input: { ...where, point: o.point } } : null),
    onDone: (o) => { onClose(); if (o.open) setParams({ tab: undefined, commit: undefined, file: undefined }); },
  });
  const send = () => go.run({ ...input, ...(message?.trim() && { message: message.trim() }) });
  if (go.fault?.code === 'GIT-04-E2') return <AuthorDialog onDone={send} onClose={go.clear} />;
  return (
    <Dialog open onClose={onClose} title={t(`undo.title.${what}`)}>
      <View state={look} skeleton="text">
        {(l) => (
          <Form submit={t(`undo.go.${l.way}`)} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={send}>
            {l.commit && <p className="font-semibold [overflow-wrap:anywhere]">{display(l.commit.subject)}</p>}
            <p>{t(`undo.way.${l.way}`, { count: l.count })}</p>
            {l.sent && l.way === 'reverse' && <Notice tone="info">{t('undo.sent')}</Notice>}
            {l.conflicts.length > 0 && <Notice tone="warning" title={t('undo.conflicts', { count: l.conflicts.length })}>{l.conflicts.slice(0, 10).map(display).join(', ')}</Notice>}
            {l.files.length > 0 && <div><h3 className="font-semibold">{t('undo.files')}</h3><ul className="max-h-60 overflow-auto">{l.files.map((f) => <li key={f.path} className="flex items-center gap-2 py-0.5"><Badge>{t(`kind.${f.kind}`)}</Badge><span className="[overflow-wrap:anywhere]">{display(f.path)}</span></li>)}</ul></div>}
            {l.way === 'reverse' && <Field label={t('undo.message')}><TextArea rows={2} value={message ?? l.message ?? ''} onChange={setMessage} /></Field>}
          </Form>
        )}
      </View>
    </Dialog>
  );
}

/** Former states of the branch: also commits that no branch leads to any more. */
export function Formers({ where, onClose }: { where: Where; onClose: () => void }) {
  const t = useT('git');
  const list = useWish<Former[]>('git.formers', where);
  const [chosen, setChosen] = useState<string>();
  if (chosen) return <UndoDialog where={where} what="since" commit={chosen} onClose={() => setChosen(undefined)} />;
  return (
    <Dialog open size="large" onClose={onClose} title={t('undo.formers')} description={t('undo.formersBody')}>
      <View state={list} isEmpty={(l) => l.length === 0} empty={{ title: t('undo.noFormers') }}>
        {(l) => <ul className="flex max-h-[60vh] flex-col divide-y divide-line overflow-auto">{l.map((f, i) => (
          <li key={`${f.id} ${i}`} className="flex flex-wrap items-center gap-2 py-2">
            <span className="min-w-0 flex-1"><span className="block truncate">{display(f.subject)}</span><span className="text-small text-soft"><span className="font-mono">{f.short}</span> {display(f.what)}</span></span>
            {f.lost && <Badge tone="warning">{t('undo.lost')}</Badge>}<Time at={f.when} />
            <Button small onClick={() => setChosen(f.id)}>{t('undo.back')}</Button>
          </li>
        ))}</ul>}
      </View>
    </Dialog>
  );
}
