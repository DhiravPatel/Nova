import { FilePen, Filter, X } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useWish, type Params } from '@/sdk';
import { Button, CodeBlock, Disclosure, IconButton, KeyValue, List, NumberInput, Page, Section, Time, Toolbar, View } from '@/ui';
import { term } from './choose.ts';
import { LevelMark } from './Results.tsx';
import type { Chosen, Detail } from './types.ts';

const pretty = (s: string) => {
  try { return JSON.stringify(JSON.parse(s), null, 2); } catch { return s; }
};

/** One entry with all its fields and what was written around it. */
export function Entry({ at, name, now, put, close }: { at: { source: string; pos: string }; name: string; now: Chosen; put: (c: Partial<Chosen> & Params) => void; close: () => void }) {
  const t = useT('log');
  const [around, setAround] = useState(5);
  const [full, setFull] = useState(false);
  const n = Math.min(100, Math.max(0, Math.round(around)));
  const state = useWish<{ entries: Detail[]; at: number }>('logs.entry', { source: at.source, pos: at.pos, before: n, after: n, ...(full && { full }) }, { keep: true });
  return (
    <Page toolbar={<Toolbar label={t('entry.title')}><h2 className="min-w-0 flex-1 truncate font-semibold">{t('entry.title')}</h2><IconButton icon={X} label={t('entry.close')} onClick={close} /></Toolbar>}>
      <View state={state} skeleton="text">
        {(d) => {
          const e = d.entries[d.at];
          if (!e) return null;
          const plain = (e.details ?? []).filter((f) => !f.nested);
          return (
            <div className="flex flex-col gap-4 p-(--pad)">
              <div className="flex flex-wrap items-center gap-2"><LevelMark level={e.level} />{e.at && <span>{format.exact(e.at)}</span>}<span className="text-soft [overflow-wrap:anywhere]">{name}</span></div>
              <CodeBlock label={t('entry.text')} text={e.text} wrap />
              {e.cut ? <div><Button small busy={full && state.old} onClick={() => setFull(true)}>{t('entry.full', { size: format.bytes(e.cut) })}</Button></div> : null}
              {e.spot && <div className="flex flex-wrap items-center gap-2"><span className="font-mono text-small [overflow-wrap:anywhere]">{e.spot.file}:{e.spot.line}</span>{e.spot.file.startsWith('/') && <Button small icon={FilePen} onClick={() => openApp('editor', { path: e.spot!.file, line: e.spot!.line })}>{t('entry.code')}</Button>}</div>}
              {(e.details?.length ?? 0) > 0 && (
                <Section title={t('entry.fields')} description={t('entry.format', { name: t(`format.is.${e.format}`) })}>
                  <KeyValue items={plain.map((f) => ({ label: f.as && f.as !== f.name ? `${f.name} (${f.as})` : f.name, copy: f.value, value: <span className="inline-flex items-center gap-1"><span className="[overflow-wrap:anywhere]">{f.value}</span><IconButton icon={Filter} label={t('entry.only', { name: f.name, value: f.value.slice(0, 60) })} onClick={() => put({ find: true, text: `${now.text} ${term(f.name, f.value)}`.trim() })} /></span> }))} />
                  {(e.details ?? []).filter((f) => f.nested).map((f) => <Disclosure key={f.name} title={f.name}><CodeBlock label={f.name} text={pretty(f.value)} wrap /></Disclosure>)}
                </Section>
              )}
              <Section title={t('entry.around')} actions={<div className="w-24"><NumberInput label={t('entry.count')} min={0} max={100} value={around} onChange={(v) => setAround(v ?? 0)} /></div>}>
                <List label={t('entry.around')} items={d.entries} itemKey={(x) => x.id} render={(x) => (
                  <div className={`font-mono text-small ${x === e ? 'font-semibold' : ''}`} aria-current={x === e || undefined}>{x.at && <span className="mr-2 text-soft"><Time at={x.at} /></span>}<span className="[overflow-wrap:anywhere]">{x.text.length > 400 ? `${x.text.slice(0, 400)}…` : x.text}</span></div>
                )} />
              </Section>
            </div>
          );
        }}
      </View>
    </Page>
  );
}
