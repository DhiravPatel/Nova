import { ArrowLeft, Sparkles } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useUnsaved, useWindow, useWish } from '@/sdk';
import { Button, Choice, Code, Field, Form, IconButton, LinkButton, Notice, Page, Select, TextArea, TextInput, Toolbar } from '@/ui';
import { BlankInput, RiskOf, Why } from './parts.tsx';
import { KINDS, placesOf, RISKS, type Blank, type Kind, type Listing, type Risk, type Snippet, type Suggestion } from './types.ts';

interface Draft { name: string; purpose: string; command: string; blanks: Blank[]; risk: Risk | ''; system: string; visible: Snippet['visible']; project: string }
type Save = Omit<Draft, 'risk' | 'system' | 'project'> & { id?: string; risk?: Risk; system?: string; project?: string; version?: number; from?: string; keep?: boolean; harmless?: boolean };

/** A new snippet, a copy, or a change (RBK-01). */
export function Edit({ list, old, copy, command, onClose }: { list: Listing; old?: Snippet; copy: boolean; command: string; onClose: () => void }) {
  const t = useT('rbk');
  const { setParams } = useWindow();
  const terminal = useCan('terminal.use');
  const [d, setD] = useState<Draft>(() => old
    ? { name: old.name, purpose: old.purpose, command: old.command, blanks: old.blanks, risk: '', system: old.system ?? '', visible: copy ? 'me' : old.visible, project: copy ? '' : old.project ?? '' }
    : { name: '', purpose: '', command, blanks: [], risk: '', system: '', visible: 'me', project: '' });
  const [begun] = useState(() => JSON.stringify(d));
  const [hint, setHint] = useState<Suggestion | null>(null);
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const set = (x: Partial<Draft>) => setD((o) => ({ ...o, ...x }));
  // Every place in the command has its blank, and no blank is without a place.
  const names = placesOf(d.command);
  const blanks = names.map((n) => d.blanks.find((b) => b.name === n) ?? { name: n, kind: 'text' as Kind });
  const blank = (n: string, x: Partial<Blank>) => set({ blanks: blanks.map((b) => (b.name === n ? { ...b, ...x } : b)) });
  const suggest = useAction<{ command: string }, Suggestion>('snippets.suggest', {
    faults: 'inline',
    onDone: (s) => {
      setHint(s);
      setD((o) => ({ ...o, name: o.name || s.name, ...(s.secret || placesOf(o.command).length ? {} : { command: s.command, blanks: s.blanks }) }));
    },
  });
  const save = useAction<Save, Snippet>('snippets.save', { faults: 'inline', invalidate: ['snippets.list', 'snippets.fill', 'snippets.versions'], done: (s) => t('edit.saved', { name: s.name }), onDone: onClose });
  useUnsaved(JSON.stringify(d) !== begun && !save.busy ? { name: d.name || t('edit.new') } : null);
  const begin = suggest.run;
  const asked = useRef(false);
  useEffect(() => {
    if (!command || asked.current) return;
    asked.current = true;
    void begin({ command });
  }, [command, begin]);
  const send = (more: { keep?: boolean; harmless?: boolean } = {}) => save.run({
    ...d, name: d.name.trim(), purpose: d.purpose.trim(), command: d.command.trim(), blanks, risk: d.risk || undefined, system: d.system || undefined, project: d.project || undefined,
    ...(old && !copy ? { id: old.id, version: old.version } : old ? { from: old.id } : {}), ...more,
  });
  const secret = save.fault?.code === 'RBK-01-E1' ? save.fault : null;
  const field = String(save.fault?.data?.['field'] ?? '');
  const wrong = (n: string) => (field === n ? save.fault?.message : undefined);
  const known = ['name', 'purpose', 'command', 'visible', 'project'].includes(field);
  const title = old && !copy ? t('edit.change', { name: old.name }) : t('edit.new');
  return (
    <Page padded toolbar={<Toolbar label={title}><IconButton icon={ArrowLeft} label={t('back')} onClick={onClose} /><span className="min-w-0 truncate font-semibold">{title}</span></Toolbar>}>
      <div className="mx-auto max-w-prose">
        <Form submit={t('edit.save')} busy={save.busy} fault={secret || known ? null : save.fault} onCancel={onClose} onSubmit={() => send()}>
          <Field label={t('column.command')} required hint={t('edit.commandHint', { example: '{{folder}}' })} error={wrong('command')}><TextArea mono rows={3} value={d.command} onChange={(v) => { set({ command: v }); setHint(null); }} autoFocus={!command} /></Field>
          <div className="flex flex-wrap items-center gap-2">
            <Button icon={Sparkles} busy={suggest.busy} disabledReason={d.command.trim() ? undefined : t('edit.first')} onClick={() => void suggest.run({ command: d.command.trim() })}>{t('edit.suggest')}</Button>
            {hint && <RiskOf risk={hint.risk} />}
          </div>
          {suggest.fault && <Notice tone="warning" title={suggest.fault.message}>{suggest.fault.next}</Notice>}
          {hint?.secret && <Notice tone="warning" title={t('edit.hasSecret')}>{t('edit.hasSecretNext')}</Notice>}
          {hint && <Why why={hint.why} />}
          {!!hint?.similar.filter((s) => s.id !== old?.id).length && (
            <p>{t('edit.similar')} {hint.similar.filter((s) => s.id !== old?.id).map((s) => <LinkButton key={s.id} className="me-2" onClick={() => setParams({ edit: undefined, from: undefined, snippet: s.id })}>{s.name}</LinkButton>)}</p>
          )}
          <Field label={t('column.name')} required error={wrong('name')}><TextInput value={d.name} onChange={(name) => set({ name })} maxLength={80} /></Field>
          <Field label={t('edit.purpose')} hint={t('edit.purposeHint')} error={wrong('purpose')}><TextArea rows={2} value={d.purpose} onChange={(purpose) => set({ purpose })} /></Field>
          {blanks.length > 0 && (
            <fieldset className="flex flex-col gap-3">
              <legend className="mb-2 font-semibold">{t('edit.blanks')}</legend>
              {blanks.map((b) => (
                <div key={b.name} role="group" aria-label={b.name} className="flex flex-col gap-3 rounded-md border border-line p-3">
                  <div><Code>{b.name}</Code></div>
                  <div className="flex flex-wrap gap-3">
                    <div className="min-w-40 flex-1"><Field label={t('edit.kind')} required><Select<Kind> value={b.kind} onChange={(kind) => blank(b.name, { kind, default: undefined, options: kind === 'choice' ? b.options ?? [] : undefined })} options={KINDS.map((k) => ({ value: k, label: t(`kind.${k}`) }))} /></Field></div>
                    <div className="min-w-40 flex-1"><Field label={t('edit.question')} hint={t('edit.questionHint')}><TextInput value={b.label ?? ''} onChange={(label) => blank(b.name, { label: label || undefined })} maxLength={80} /></Field></div>
                  </div>
                  {b.kind === 'choice' && <Field label={t('edit.options')} required hint={t('edit.optionsHint')}><TextArea mono rows={3} value={(b.options ?? []).join('\n')} onChange={(v) => blank(b.name, { options: v.split('\n') })} /></Field>}
                  {b.kind !== 'secret' ? <Field label={t('edit.default')}><BlankInput blank={{ ...b, options: b.options?.filter((o) => o.trim()) }} value={b.default ?? ''} onChange={(v) => blank(b.name, { default: v || undefined })} /></Field>
                    : <p className="text-soft">{t(old?.kept.includes(b.name) && !copy ? 'edit.secretKept' : 'edit.secretAsked')}</p>}
                </div>
              ))}
            </fieldset>
          )}
          <Choice<Snippet['visible']> label={t('edit.visible')} value={d.visible} onChange={(visible) => set({ visible })} options={(['me', 'project', 'team'] as const).map((v) => ({ value: v, label: t(`visible.${v}`) }))} />
          {wrong('visible') && <p role="alert" className="text-danger">{wrong('visible')}</p>}
          {(d.visible === 'project' || d.project) && <Field label={t('edit.project')} required={d.visible === 'project'} error={wrong('project')}><Select value={d.project} onChange={(project) => set({ project })} options={[...(d.visible === 'project' ? [] : [{ value: '', label: t('edit.noProject') }]), ...(projects.data?.projects ?? []).map((p) => ({ value: p.id, label: p.name }))]} /></Field>}
          <Field label={t('edit.risk')} required hint={t('edit.riskHint')}><Select value={d.risk} onChange={(risk) => set({ risk })} options={[{ value: '' as const, label: t('edit.judged') }, ...RISKS.slice(1).map((r) => ({ value: r, label: t(`risk.${r}`) }))]} /></Field>
          <Field label={t('edit.system')} required><Select value={d.system} onChange={(system) => set({ system })} options={[{ value: '', label: t('edit.every') }, ...(d.system && d.system !== list.system ? [{ value: d.system, label: d.system }] : []), { value: list.system, label: list.label }].filter((o, i, a) => o.label && a.findIndex((x) => x.value === o.value) === i)} /></Field>
          {old?.released && !copy && <Notice tone="info" title={t('edit.released')} />}
          {!terminal && <p className="text-soft">{t('edit.noTerminal')}</p>}
          {secret && (
            <Notice tone="warning" title={secret.message} action={secret.data?.['moves'] ? { label: t('edit.move'), run: () => send({ keep: true }) } : { label: t('edit.harmless'), run: () => send({ harmless: true }) }}>
              {secret.data?.['moves'] ? t('edit.moveBody') : t('edit.harmlessBody')}
            </Notice>
          )}
        </Form>
      </div>
    </Page>
  );
}
