import { ExternalLink, FileDown, Search, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, listApps, notify, openApp, saveText, useAction, useCan, useUnsaved, useWish } from '@/sdk';
import { Button, Choice, CodeBlock, Field, FileButton, Form, KeyValue, LinkButton, Notice, Section, Select, TextArea, TextInput } from '@/ui';
import { Picture } from './Picture.tsx';
import type { Attached, Kind, Report, ReportIn } from './types.ts';

const kinds: Kind[] = ['problem', 'idea', 'question', 'hole'];

/** Three questions, a complete look at the result, and only then a way out of this browser (HLP-08). NOVA sends nothing. */
export function ReportPage({ from, code: given, gap }: { from: string; code: string; gap: string }) {
  const t = useT('hlp');
  const [kind, setKind] = useState<Kind>(gap ? 'question' : 'problem');
  const [did, setDid] = useState(gap ? t('report.gap', { text: gap }) : '');
  const [expected, setExpected] = useState(gap ? t('report.gapTried') : '');
  const [happened, setHappened] = useState('');
  const [code, setCode] = useState(given);
  const [module, setModule] = useState(listApps().find((a) => a.id === from)?.module ?? '');
  const [report, setReport] = useState<Report | null>(null);
  const prepare = useAction<ReportIn, Report>('hlp.report.prepare', { faults: 'inline', onDone: setReport });
  useUnsaved(did || expected || happened ? { name: t('report.name') } : null);
  const ask = kind === 'idea' || kind === 'question' ? kind : 'problem';
  const empty = !(did + expected + happened).trim();
  const reset = () => { setDid(''); setExpected(''); setHappened(''); setCode(''); setReport(null); };
  const apps = [...new Map(listApps().map((a) => [a.module, a])).values()];
  return (
    <div className="h-full overflow-y-auto p-(--pad)">
      <div className="max-w-prose">
        {report ? <Look report={report} onBack={() => setReport(null)} onDiscard={reset} /> : (
          <Form submit={t('report.read')} busy={prepare.busy} fault={prepare.fault} disabledReason={empty ? t('report.empty') : undefined}
            onSubmit={() => prepare.run({ kind, did, expected, happened, code: code.trim() || undefined, module: module || undefined })}>
            <p className="text-soft">{t('report.about')}</p>
            <Choice label={t('report.kind')} value={kind} onChange={setKind} options={kinds.map((k) => ({ value: k, label: t(`report.kinds.${k}`), hint: k === 'hole' ? t('report.holeHint') : undefined }))} />
            <Field label={t(`report.ask.${ask}.did`)}><TextArea value={did} onChange={setDid} rows={3} /></Field>
            <Field label={t(`report.ask.${ask}.expected`)}><TextArea value={expected} onChange={setExpected} rows={3} /></Field>
            <Field label={t(`report.ask.${ask}.happened`)}><TextArea value={happened} onChange={setHappened} rows={4} /></Field>
            <Field label={t('report.part')}><Select value={module || 'none'} onChange={(v) => setModule(v === 'none' ? '' : v)} options={[{ value: 'none', label: t('report.noPart') }, ...apps.map((a) => ({ value: a.module, label: t(`part.${a.module}`) }))]} /></Field>
            <Field label={t('report.code')} hint={t('report.codeHint')}><TextInput value={code} onChange={setCode} mono /></Field>
          </Form>
        )}
      </div>
    </div>
  );
}

function Look({ report: r, onBack, onDiscard }: { report: Report; onBack: () => void; onDiscard: () => void }) {
  const t = useT('hlp');
  const [facts, setFacts] = useState<Attached | null>(null);
  const [picture, setPicture] = useState<File | null>(null);
  const whole = `# ${r.title}\n\n${r.text}${facts ? `\n### ${t('report.factsHead')}\n\n${facts.text}\n` : ''}`;
  const out = (url?: string) => window.open(url, '_blank', 'noopener,noreferrer');
  const ways = !r.hole && !!r.open;
  const store = () => {
    saveText(r.hole ? 'nova-report-confidential.md' : 'nova-report.md', whole, 'text/markdown');
    // HLP-08-E1
    notify({ tone: 'success', text: t('report.stored'), body: t('report.storedNext') });
  };
  // Without a network there is no sense in a button that opens a page there.
  const online = navigator.onLine;
  return (
    <div className="flex flex-col gap-5">
      <Section title={t('report.look')} description={t('report.lookBody')}>
        <CodeBlock text={whole} label={t('report.look')} wrap maxHeight="28rem" />
        <p className="mt-2 text-small text-soft">{r.hidden + (facts?.hidden ?? 0) > 0 ? t('report.hidden', { count: r.hidden + (facts?.hidden ?? 0) }) : t('report.nothingHidden')}</p>
      </Section>
      <Attach facts={facts} onFacts={setFacts} />
      {picture ? <Picture key={`${picture.name}${picture.size}`} file={picture} onRemove={() => setPicture(null)} /> : (
        <div><FileButton accept="image/png,image/jpeg,image/webp" onFiles={(f) => setPicture(f[0] ?? null)}>{t('picture.choose')}</FileButton><p className="mt-1 text-small text-soft">{t('picture.stays')}</p></div>
      )}
      {r.hole && <Hole r={r} />}
      {!r.hole && !r.place.issues && <Notice>{t('report.noPlace')}</Notice>}
      {ways && !online && <Notice tone="warning" title={t('report.offline')}>{t('report.storedNext')}</Notice>}
      {ways && online && facts && <Notice>{t('report.factsByHand')}</Notice>}
      <div className="flex flex-wrap gap-2">
        {ways && online && <Button icon={Search} onClick={() => out(r.search)}>{t('report.same')}</Button>}
        {ways && online && <Button variant="primary" icon={ExternalLink} onClick={() => out(r.open)}>{t('report.open')}</Button>}
        <Button variant={ways && online ? 'normal' : 'primary'} icon={FileDown} onClick={store}>{t('report.store')}</Button>
        <Button onClick={onBack}>{t('report.back')}</Button>
        <Button icon={Trash2} onClick={onDiscard}>{t('report.discard')}</Button>
      </div>
      {ways && online && <p className="text-small text-soft">{t('report.ownBrowser')}</p>}
    </div>
  );
}

function Hole({ r }: { r: Report }) {
  const t = useT('hlp');
  return (
    <Notice tone="warning" title={t('hole.title')}>
      <p>{r.because ? t('hole.because', { word: r.because }) : t('hole.body')}</p>
      {r.place.mail ? <div className="mt-2"><KeyValue items={[{ label: t('hole.mail'), value: r.place.mail, copy: r.place.mail }, ...(r.place.key ? [{ label: t('hole.key'), value: r.place.key, copy: r.place.key }] : [])]} /></div> : <p className="mt-2">{t('hole.noPlace')}</p>}
    </Notice>
  );
}

/** Facts that were collected, read and stored in Updates (UPD-10). Attaching them is recorded. */
function Attach({ facts, onFacts }: { facts: Attached | null; onFacts: (f: Attached | null) => void }) {
  const t = useT('hlp');
  const may = useCan('server.settings');
  const list = useWish<{ name: string; at: string; size: number }[]>('upd.facts.list', {}, { enabled: may });
  const attach = useAction<{ name: string }, Attached>('hlp.report.attach', { onDone: onFacts });
  const [name, setName] = useState('');
  if (!may || (list.fault && !list.data)) return null;
  if (facts) return <Notice tone="success" title={t('facts.attached', { name: facts.name })} action={{ label: t('facts.take'), run: () => onFacts(null) }}>{t('facts.read')}</Notice>;
  if (!list.data?.length) return <p className="text-small text-soft">{t('facts.none')} <LinkButton onClick={() => openApp('updates', { tab: 'health' })}>{t('facts.collect')}</LinkButton></p>;
  const chosen = name || list.data[0]!.name;
  return (
    <div className="flex flex-wrap items-end gap-2">
      <div className="min-w-60"><Field label={t('facts.choose')}><Select value={chosen} onChange={setName} options={list.data.map((f) => ({ value: f.name, label: f.name, hint: `${format.date(f.at)}, ${format.bytes(f.size)}` }))} /></Field></div>
      <Button busy={attach.busy} onClick={() => void attach.run({ name: chosen })}>{t('facts.attach')}</Button>
    </div>
  );
}
