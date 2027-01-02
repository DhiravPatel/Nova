import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction } from '@/sdk';
import { Choice, Dialog, Form, Notice } from '@/ui';
import type { Mode, Service } from './types.ts';

interface Answer { unit: string; before: Mode; mode: Mode }

/** With the server, when needed, or never (SVC-03). */
export function useMode(onDone?: () => void) {
  const t = useT('svc');
  return useAction<{ unit: string; mode: Mode }, Answer>('services.start-mode', {
    faults: 'inline', done: (o, x) => t(`mode.done.${o.mode}`, { name: short(x.unit) }), undo: (o, x) => (o.before === o.mode ? null : { action: 'services.start-mode', input: { unit: x.unit, mode: o.before } }),
    invalidate: ['services.get', 'services.explain', 'server.power.look', 'services.timers'], onDone,
  });
}
export const short = (unit: string) => unit.replace(/\.service$/, '');

export function ModeDialog({ service: s, onClose }: { service: Service; onClose: () => void }) {
  const t = useT('svc');
  const [mode, setMode] = useState<Mode>(s.mode);
  const set = useMode(onClose);
  return (
    <Dialog open onClose={onClose} title={t('mode.title', { name: s.name })} description={t('mode.body')}>
      <Form submit={t('mode.save')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => (mode === s.mode ? onClose() : set.run({ unit: s.unit, mode }))}>
        {s.missing && <Notice tone="warning">{t('mode.missing')}</Notice>}
        <Choice label={t('mode.label')} value={mode} onChange={setMode} options={(['server', 'needed', 'never'] as const).map((m) => ({ value: m, label: t(`mode.${m}`), hint: t(`mode.${m}Hint`) }))} />
      </Form>
    </Dialog>
  );
}
