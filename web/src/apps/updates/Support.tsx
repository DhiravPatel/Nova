import { Download, FileText, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, saveText, useAction, useWish, wish } from '@/sdk';
import { Button, Checkbox, Field, IconButton, Notice, Section, Select, TextInput, View } from '@/ui';
import type { FactFile, FactPart, Facts } from './types.ts';

const kinds = ['versions', 'states', 'settings', 'errors'] as const;
const periods = ['1', '6', '24', '72', '168'] as const;

/** UPD-10: collected, read and shortened here, then stored. Nothing is sent. */
export function Support() {
  const t = useT('updates');
  const [contains, setContains] = useState<string[]>(['versions', 'states', 'errors']);
  const [hours, setHours] = useState<(typeof periods)[number]>('24');
  const [facts, setFacts] = useState<Facts | null>(null);
  const collect = useAction<{ contains: string[]; hours: number }, Facts>('upd.facts.collect');
  return (
    <Section title={t('facts.title')} description={t('facts.body')}>
      <div className="flex flex-col gap-4">
        {facts ? <Read facts={facts} onClose={() => setFacts(null)} /> : (
          <>
            <fieldset className="flex flex-col gap-1">
              <legend className="mb-1 font-semibold">{t('facts.contains')}</legend>
              {kinds.map((k) => <Checkbox key={k} label={t(`facts.choice.${k}`)} checked={contains.includes(k)} onChange={(on) => setContains((l) => (on ? [...l, k] : l.filter((x) => x !== k)))} />)}
            </fieldset>
            <div className="max-w-60"><Field label={t('facts.period')}><Select value={hours} onChange={setHours} options={periods.map((p) => ({ value: p, label: t(`facts.hours.${p}`) }))} /></Field></div>
            <div><Button icon={FileText} busy={collect.busy} disabledReason={contains.length === 0 ? t('facts.none') : undefined}
              onClick={() => void collect.run({ contains, hours: Number(hours) }).then((f) => f && setFacts(f))}>{t('facts.collect')}</Button></div>
          </>
        )}
        <Stored />
      </div>
    </Section>
  );
}

const words = (s: string) => s.split(',').map((w) => w.trim()).filter(Boolean);
/** The server leaves out the same lines when it stores the text. */
export const shorten = (text: string, without: string[]) =>
  text.split('\n').filter((l) => !without.some((w) => l.toLowerCase().includes(w.toLowerCase()))).join('\n');

function Read({ facts, onClose }: { facts: Facts; onClose: () => void }) {
  const t = useT('updates');
  const [off, setOff] = useState<string[]>([]);
  const [without, setWithout] = useState('');
  const store = useAction<{ id: string; parts: string[]; without: string[] }, FactFile>('upd.facts.store', { done: (f) => t('facts.stored', { name: f.name }), invalidate: 'upd.facts.list' });
  const parts = facts.parts.filter((p) => !off.includes(p.id)).map((p) => p.id);
  const gone = words(without);
  return (
    <div className="flex flex-col gap-4">
      <Notice tone="info" title={t('facts.read')}>{t('facts.readBody')}</Notice>
      {facts.parts.map((p) => <PartText key={p.id} p={p} kept={!off.includes(p.id)} without={gone} onKeep={(on) => setOff((l) => (on ? l.filter((x) => x !== p.id) : [...l, p.id]))} />)}
      <Field label={t('facts.without')} hint={t('facts.withoutHint')}><TextInput value={without} onChange={setWithout} /></Field>
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" busy={store.busy} disabledReason={parts.length === 0 ? t('facts.none') : undefined}
          onClick={() => void store.run({ id: facts.id, parts, without: gone }).then((f) => f && onClose())}>{t('facts.store')}</Button>
        <Button onClick={onClose}>{t('facts.discard')}</Button>
      </div>
    </div>
  );
}

function PartText({ p, kept, without, onKeep }: { p: FactPart; kept: boolean; without: string[]; onKeep: (on: boolean) => void }) {
  const t = useT('updates');
  const name = p.id.startsWith('part-') ? t(`health.part.${p.id.slice(5)}`) : t(`facts.part.${p.id}`);
  return (
    <div className="flex flex-col gap-1">
      <Checkbox checked={kept} onChange={onKeep} label={t('facts.keep', { part: name })} />
      {kept && p.missing && <p>{p.missing}</p>}
      {kept && p.text && <pre tabIndex={0} aria-label={name} className="max-h-80 overflow-auto rounded-md border border-line bg-raised p-2 font-mono text-small whitespace-pre-wrap [overflow-wrap:anywhere]">{shorten(p.text, without)}</pre>}
    </div>
  );
}

function Stored() {
  const t = useT('updates');
  const files = useWish<FactFile[]>('upd.facts.list', {});
  const del = useAction<{ name: string }>('upd.facts.delete', { done: () => t('facts.deleted'), invalidate: 'upd.facts.list' });
  const save = async (name: string) => saveText(name, (await wish<{ text: string }>('upd.facts.get', { name })).text);
  return (
    <View state={files} skeleton="list">{(l) => l.length === 0 ? null : (
      <div>
        <h3 className="font-semibold">{t('facts.files')}</h3>
        <ul>{l.map((f) => (
          <li key={f.name} className="flex flex-wrap items-center gap-2 border-b border-line py-1 last:border-0">
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{f.name}</span><span className="text-soft">{format.bytes(f.size)}</span>
            <IconButton icon={Download} label={`${t('facts.save')}: ${f.name}`} onClick={() => void save(f.name)} />
            <IconButton icon={Trash2} label={`${t('facts.delete')}: ${f.name}`} onClick={() => void del.run({ name: f.name })} />
          </li>
        ))}</ul>
      </div>
    )}</View>
  );
}
