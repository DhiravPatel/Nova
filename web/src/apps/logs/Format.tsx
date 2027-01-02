import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useWish } from '@/sdk';
import { Button, Checkbox, CodeBlock, Combobox, Dialog, Field, Form, KeyValue, Notice, Select, TextInput, View } from '@/ui';
import { nameOf } from './choose.ts';
import type { FormatTrial, Listed } from './types.ts';

/** How the lines of one source are read, and in which zone it writes its times (LOG-04, LOG-01-E2). */
export function FormatDialog({ sources, formats, onClose }: { sources: Listed[]; formats: string[]; onClose: () => void }) {
  const t = useT('log');
  const [key, setKey] = useState(sources[0]?.key ?? '');
  const s = sources.find((x) => x.key === key);
  return (
    <Dialog open onClose={onClose} title={t('format.title')} description={t('format.body')}>
      {!s ? <Notice>{t('format.none')}</Notice> : (
        <div className="flex flex-col gap-4">
          {sources.length > 1 && <Field label={t('results.source')}><Select value={key} onChange={setKey} options={sources.map((x) => ({ value: x.key, label: nameOf(x, t) }))} /></Field>}
          <One key={key} s={s} formats={formats} onClose={onClose} />
        </div>
      )}
    </Dialog>
  );
}

function One({ s, formats, onClose }: { s: Listed; formats: string[]; onClose: () => void }) {
  const t = useT('log');
  const manage = useCan('logs.manage');
  const [format, setFormat] = useState(s.own ? 'own' : (s.format ?? ''));
  const [own, setOwn] = useState(s.own ?? '');
  const [tried, setTried] = useState(s.own ?? '');
  const [zone, setZone] = useState(s.zone ?? '');
  const [kept, setKept] = useState(!!s.kept);
  const trial = useWish<FormatTrial>('logs.format', { source: s.key, ...(format === 'own' ? { own: tried } : format && { format }) }, { enabled: format !== 'own' || !!tried });
  const save = useAction<Record<string, unknown>>('logs.source.set', {
    faults: 'inline', invalidate: ['logs.list', 'logs.format', 'logs.storage'], onDone: onClose, done: () => t('format.saved', { name: nameOf(s, t) }),
    undo: () => ({ action: 'logs.source.set', input: { key: s.key, format: s.own ? 'own' : (s.format ?? ''), own: s.own ?? '', zone: s.zone ?? '', kept: !!s.kept } }),
  });
  return (
    <Form submit={t('format.save')} busy={save.busy} fault={save.fault} onCancel={onClose} disabledReason={manage ? undefined : t('format.noRight')} onSubmit={() => save.run({ key: s.key, format, ...(format === 'own' && { own }), zone: zone.trim(), kept })}>
      <Field label={t('format.choose')}><Select value={format} onChange={setFormat} options={[{ value: '', label: t('format.found') }, ...formats.map((f) => ({ value: f, label: t(`format.is.${f}`) })), { value: 'own', label: t('format.own') }]} /></Field>
      {format === 'own' && <Field label={t('format.pattern')} hint={t('format.patternHint', { example: '(?P<status>\\d+) (?P<message>.*)' })} required><TextInput mono value={own} onChange={setOwn} onEnter={() => setTried(own)} /></Field>}
      {format === 'own' && <div><Button disabledReason={own.trim() ? undefined : t('format.noPattern')} onClick={() => setTried(own)}>{t('hiding.test')}</Button></div>}
      {(format !== 'own' || tried) && (
        <View state={trial} skeleton="text">
          {(r) => (
            <div className="flex flex-col gap-3">
              {r.before && <Notice tone="warning" title={t('format.changed', { before: t(`format.is.${r.before}`), now: t(`format.is.${r.format}`) })} />}
              {r.warning ? <Notice tone="warning" title={r.warning.message}>{r.warning.next}</Notice> : <Notice tone={r.of ? 'success' : 'info'} title={r.of ? t('format.fits', { fits: r.fits, of: r.of, name: t(`format.is.${r.format}`) }) : t('format.noLines')} />}
              {r.not.length > 0 && <CodeBlock label={t('format.not')} text={r.not.join('\n')} wrap maxHeight="8rem" />}
              {r.example && <div><h3 className="mb-1 font-semibold">{t('format.example')}</h3>{r.text && <CodeBlock label={t('entry.text')} text={r.text} wrap maxHeight="6rem" />}<KeyValue items={r.example.fields.map((f) => ({ label: f.name, value: f.value }))} /></div>}
            </div>
          )}
        </View>
      )}
      <Field label={t('format.zone')} hint={t('format.zoneHint')}><Combobox value={zone} onChange={setZone} options={zones().map((z) => ({ value: z, label: z }))} /></Field>
      <Checkbox checked={kept} onChange={setKept} label={t('format.kept')} hint={t('format.keptHint')} />
    </Form>
  );
}

const zones = (): string[] => ['UTC', ...Intl.supportedValuesOf('timeZone')];
