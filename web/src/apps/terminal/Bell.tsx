import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction } from '@/sdk';
import { shellName, type ShellInfo } from '@/shared/terminal';
import { Button, Checkbox, Choice, Dialog, Field, Form, NumberInput, TextInput } from '@/ui';

/** Says when a long command has ended (TRM-14). */
export function BellDialog({ info, home, onInfo, onClose }: { info: ShellInfo; home?: string; onInfo: (i: ShellInfo) => void; onClose: () => void }) {
  const t = useT('trm');
  const b = info.bell;
  const [finished, setFinished] = useState(b ? !!b.finished : !!info.marks);
  const [failed, setFailed] = useState(!!b?.failed);
  const [silent, setSilent] = useState(b ? !!b.silentMs : !info.marks);
  const [minutes, setMinutes] = useState<number | null>(b?.silentMs ? Math.max(1, Math.round(b.silentMs / 60_000)) : 5);
  const [text, setText] = useState(b?.text ?? '');
  const [where, setWhere] = useState<'desktop' | 'channels'>(b?.outside ? 'channels' : 'desktop');
  const set = useAction<Record<string, unknown>, ShellInfo>('terminal.bell', { faults: 'inline', onDone: (i) => { onInfo(i); onClose(); }, done: (_, i) => t(Object.keys(i).length > 2 ? 'bell.on' : 'bell.isOff') });
  const some = finished || failed || silent || !!text;
  return (
    <Dialog open onClose={onClose} title={t('bell.title')} description={t('bell.about', { name: shellName(info, home) })}
      footer={b && <Button onClick={() => void set.run({ id: info.id })}>{t('bell.off')}</Button>}>
      <Form submit={t('bell.verb')} busy={set.busy} fault={set.fault} onCancel={onClose} disabledReason={some ? undefined : t('bell.choose')}
        onSubmit={() => set.run({ id: info.id, where, finished: finished || undefined, failed: failed || undefined, silent: silent ? (minutes ?? 5) * 60 : undefined, text: text || undefined })}>
        {info.marks ? (
          <>
            <Checkbox checked={finished} onChange={setFinished} label={t('bell.finished')} />
            <Checkbox checked={failed} onChange={setFailed} label={t('bell.failed')} />
          </>
        ) : <p>{t('bell.noMarks')}</p>}
        <Checkbox checked={silent} onChange={setSilent} label={t('bell.silent')} hint={t('bell.silentHint')} />
        {silent && <Field label={t('bell.minutes')} required><NumberInput value={minutes} onChange={setMinutes} min={1} max={1440} unit={t('root.unit')} /></Field>}
        <Field label={t('bell.text')} hint={t('bell.textHint')}><TextInput value={text} onChange={setText} maxLength={200} /></Field>
        <Choice<'desktop' | 'channels'> label={t('bell.where')} value={where} onChange={setWhere} options={[{ value: 'desktop', label: t('bell.desktop') }, { value: 'channels', label: t('bell.channels'), hint: t('bell.channelsHint') }]} />
      </Form>
    </Dialog>
  );
}
