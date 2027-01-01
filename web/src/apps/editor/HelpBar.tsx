import { Brain, LoaderCircle } from 'lucide-react';
import { useState, useSyncExternalStore } from 'react';
import { useT } from '@/i18n';
import { format, notifyFault, openApp, toFault, useCan, useRun, wish } from '@/sdk';
import { Button, Dialog, Field, Form, JobProgress, Menu, Notice, NumberInput, TextInput, type MenuItem } from '@/ui';
import type { Help, Offer } from './help.ts';

const offerFor = (help: Help, path: string): Offer | undefined => help.out?.helpers.find((o) => o.exts.includes(path.slice(path.lastIndexOf('.') + 1).toLowerCase()));

/** Offers help for the language of the open file, and says honestly what it costs (EDT-06). Nothing is fetched or started without the person. */
export function HelpOffer({ help, file, onTrust }: { help: Help; file: string; onTrust: () => void }) {
  const t = useT('edt');
  useSyncExternalStore(help.on, help.get);
  const may = useCan('editor.helpers');
  const [away, setAway] = useState<ReadonlySet<string>>(new Set());
  const [budget, setBudget] = useState<string | null>(null);
  const o = offerFor(help, file);
  const out = help.out;
  const install = useRun<{ kind: string }>('editor.helper.install', () => void help.look().then(() => o && help.start(o.id), notifyFault));
  if (!o || !out || !may || away.has(o.id)) return null;
  const l = help.links.get(o.id);
  const s = l?.state;
  const close = () => setAway(new Set([...away, o.id]));
  const choose = (start: '' | 'always' | 'never') => wish('editor.helper.choose', { path: help.root, start }).then(() => help.look(), notifyFault);
  const sizes = { need: format.bytes(o.needMB * 1048576), free: format.bytes(out.freeMB * 1048576) };
  const dialog = budget === o.id && <Budget help={help} offer={o} onClose={() => setBudget(null)} />;
  if (install.job) return <div className="p-2"><JobProgress job={install.job} /></div>;
  if (install.fault) return <Notice tone="warning" title={install.fault.code === 'CONFLICT' ? install.fault.message : t('help.noDownload')} action={{ label: t('help.again'), run: () => install.go({ kind: o.id }) }} onClose={() => { install.clear(); close(); }}>{t('help.noDownloadBody', { said: install.fault.message })}</Notice>;
  if (l?.fault) return <Notice tone="warning" title={l.fault.message} action={{ label: t('help.again'), run: () => help.start(o.id) }} onClose={close}>{l.fault.next}</Notice>;
  if (s?.phase === 'off') {
    if (s.reason === 'memory') return <>{dialog}<Notice tone="warning" title={t('help.limit', { name: o.title, limit: format.bytes(s.limitMB * 1048576) })} action={{ label: t('help.choose'), run: () => setBudget(o.id) }} onClose={close}>{t('help.limitBody')}</Notice></>;
    if (s.reason === 'pressure') return <Notice tone="warning" title={t('help.pressure', { name: o.title })} action={{ label: t('help.start', { name: o.title }), run: () => help.start(o.id) }} onClose={close}>{t('help.pressureBody')}</Notice>;
    if (s.reason === 'crash' || s.reason === 'failed') return <Notice tone="warning" title={t('help.crash', { name: o.title })} action={{ label: t('help.start', { name: o.title }), run: () => help.start(o.id) }} onClose={close}><span className="whitespace-pre-wrap">{s.detail?.slice(0, 600)}</span></Notice>;
    return null;
  }
  if (l) return null;
  if (out.ask === 'never' && out.why !== 'low-memory') return null;
  if (!out.trusted) return <Notice title={t('help.trust', { name: o.title })} action={{ label: out.project ? t('help.trustProject') : t('help.trustFolder'), run: onTrust }} onClose={close}>{out.never && !out.project ? t('help.trustNever') : t('help.trustBody')}</Notice>;
  if (o.missing === 'node') return <Notice title={t('help.node', { name: o.title })} action={{ label: t('help.openRuntimes'), run: () => openApp('projects', { runtimes: true }) }} onClose={close} />;
  if (o.missing) return <Notice title={t('help.byHand', { name: o.title })} onClose={close}>{t('help.byHandBody')}</Notice>;
  if (out.why === 'low-memory') return <Notice title={t('help.low', { name: o.title })} action={{ label: t('help.start', { name: o.title }), run: () => choose('always').then(() => help.start(o.id)) }} onClose={close}>{t('help.lowBody')}</Notice>;
  if (!o.installed) return <Notice title={t('help.install', { name: o.title })} action={{ label: t('help.installVerb', { size: format.bytes(o.download ?? 0) }), run: () => install.go({ kind: o.id }) }} onClose={close}>{t('help.installBody', { from: o.from ?? '', version: o.version ?? '', ...sizes })}</Notice>;
  return (
    <Notice title={t('help.ready', { name: o.title })} action={{ label: t('help.start', { name: o.title }), run: () => help.start(o.id) }} onClose={close}>
      {t('help.readyBody', sizes)}
      <span className="mt-1 flex flex-wrap gap-2"><Button small variant="quiet" onClick={() => void choose('always').then(() => help.start(o.id))}>{t('help.always')}</Button><Button small variant="quiet" onClick={() => void choose('never').then(close)}>{t('help.never')}</Button></span>
    </Notice>
  );
}

function Budget({ help, offer, onClose }: { help: Help; offer: Offer; onClose: () => void }) {
  const t = useT('edt');
  const now = help.links.get(offer.id)?.state?.limitMB ?? 512;
  const most = Math.floor((help.out?.totalMB ?? 4096) / 2);
  const [mb, setMb] = useState<number | null>(Math.min(most, now * 2));
  const [part, setPart] = useState('');
  return (
    <Dialog open onClose={onClose} title={t('help.budget', { name: offer.title })} description={t('help.budgetBody')}>
      <Form submit={t('help.start', { name: offer.title })} cancel={t('help.without')} onCancel={onClose} onSubmit={() => { help.start(offer.id, mb ?? 0, part.trim().replace(/^\/+|\/+$/g, '')); onClose(); }}>
        <Field label={t('help.memory')} required hint={t('help.memoryHint', { free: format.bytes((help.out?.freeMB ?? 0) * 1048576) })} check={() => (mb === null || mb < 128 || mb > most ? t('help.memoryRange', { most }) : null)}><NumberInput value={mb} onChange={setMb} min={128} max={most} step={128} unit="MB" /></Field>
        <Field label={t('help.part')} hint={t('help.partHint')}><TextInput mono value={part} onChange={setPart} /></Field>
      </Form>
    </Dialog>
  );
}

/** The helper of this file in the status line, with its memory. */
export function HelpStatus({ help, file }: { help: Help; file: string }) {
  const t = useT('edt');
  useSyncExternalStore(help.on, help.get);
  const [budget, setBudget] = useState(false);
  const o = offerFor(help, file);
  const s = o && help.links.get(o.id)?.state;
  if (!o || !s) return null;
  const word = s.phase === 'ready' ? format.bytes(s.memoryMB * 1048576) : s.phase === 'starting' ? t('help.starting') : t(`help.off-${s.reason ?? 'idle'}`);
  const items: MenuItem[] = [
    ...(s.phase === 'off' ? [{ label: t('help.start', { name: o.title }), run: () => help.start(o.id) }] : [{ label: t('help.stop', { name: o.title }), run: () => help.stop(o.id) }]),
    { label: t('help.choose'), run: () => setBudget(true) },
    { label: t('help.never'), run: () => wish('editor.helper.choose', { path: help.root, start: 'never' }).then(() => { help.stop(o.id); return help.look(); }, (e: unknown) => notifyFault(toFault(e))) },
  ];
  return (
    <>
      <Menu side="top" label={t('help.title')} items={items} header={<span className="text-small text-soft">{t('help.uses', { memory: format.bytes(s.memoryMB * 1048576), limit: format.bytes(s.limitMB * 1048576) })}</span>}
        trigger={<Button small variant="quiet" icon={s.phase === 'starting' ? LoaderCircle : Brain} aria-label={`${t('help.title')}: ${o.title} ${word}`}>{o.title} {word}</Button>} />
      {budget && <Budget help={help} offer={o} onClose={() => setBudget(false)} />}
    </>
  );
}
