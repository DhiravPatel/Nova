import { useT } from '@/i18n';
import { canOpenObject, format, openObject, useCan, useWish, type WishState } from '@/sdk';
import { Button, Code, CodeBlock, Dialog, Disclosure, KeyValue, Notice, State, View } from '@/ui';
import { tones, whoOf } from './log.ts';
import type { Entry, Step } from './types.ts';
import { sentence } from './words.ts';

type Whole = Entry & { steps?: Step[] };
interface Ways { onFilter?: (f: Record<string, string>) => void; onHistory?: (o: Entry['object']) => void }

/** `known` is shown to people who see an entry only as part of a history or as one about themselves. */
export function EntryDialog({ id, known, onClose, ...ways }: { id: string; known?: Entry; onClose: () => void } & Ways) {
  const t = useT('audit');
  const whole = useCan('audit.read');
  const asked = useWish<Whole>('audit.get', { id }, { enabled: whole });
  const entry: WishState<Whole> = known && (!whole || asked.fault) ? { ...asked, data: known, fault: null, loading: false } : asked;
  const e = entry.data;
  return (
    <Dialog open onClose={onClose} size="large" title={e ? sentence(t, e) : t('entry.title')}>
      <View state={entry} skeleton="text">{(e) => <Body e={e} {...ways} />}</View>
    </Dialog>
  );
}

function Body({ e, onFilter, onHistory }: { e: Whole } & Ways) {
  const t = useT('audit');
  const detail = Object.entries(e.detail ?? {}).filter(([k]) => !['error', 'raised', 'raisedFor', 'program', 'programId'].includes(k));
  const name = e.object.name || e.object.id;
  return (
    <div className="flex flex-col gap-4">
      {e.result === 'unknown' && <Notice tone="warning" title={t('results.unknown')}>{t('entry.unknownBody')}</Notice>}
      <KeyValue items={[
        { label: t('entry.result'), value: <span className="flex flex-col"><State tone={tones[e.result]}>{t(`results.${e.result}`)}</State>{e.result !== 'unknown' && e.error && <span>{e.says} <Code>{e.error}</Code></span>}</span> },
        { label: t('entry.at'), value: format.exact(e.at) },
        { label: t('entry.person'), value: whoOf(t, e) },
        { label: t('entry.way'), value: t(`way.${e.way}`, { ip: e.ip || '–' }) },
        ...(name ? [{ label: t('entry.object'), value: name, copy: e.object.id || name }] : []),
        ...(e.endedAt ? [{ label: t('entry.took'), value: format.duration(e.tookMs) }] : []),
        { label: t('entry.risk'), value: t.has(`risk.${e.risk}`) ? t(`risk.${e.risk}`) : e.risk },
        { label: t('entry.technical'), value: <Code>{e.action}</Code> },
      ]} />
      <div className="flex flex-wrap gap-2">
        {canOpenObject(e.object) && <Button onClick={() => openObject(e.object)}>{t('entry.open', { name })}</Button>}
        {onHistory && e.object.id && <Button onClick={() => onHistory(e.object)}>{t('entry.history')}</Button>}
        {onFilter && e.object.id && <Button onClick={() => onFilter({ object: e.object.id, objectName: name })}>{t('entry.sameObject')}</Button>}
        {onFilter && e.raised && <Button onClick={() => onFilter({ raised: e.raised! })}>{t('raisedAll')}</Button>}
        {onFilter && e.person && <Button onClick={() => onFilter({ person: e.person })}>{t('entry.samePerson')}</Button>}
      </div>
      {detail.length > 0 && <Disclosure title={t('entry.details')} open><CodeBlock label={t('entry.details')} wrap text={JSON.stringify(Object.fromEntries(detail), null, 2)} /></Disclosure>}
      {e.steps && <Disclosure title={t('entry.steps')}>
        {e.steps.map((s) => (
          <KeyValue key={s.seq} items={[{ label: t(s.phase === 'intent' ? 'entry.intent' : 'entry.after'), value: format.exact(s.at) }, { label: t('entry.fingerprint'), value: <Code>{s.hash}</Code>, copy: s.hash }]} />
        ))}
      </Disclosure>}
    </div>
  );
}
