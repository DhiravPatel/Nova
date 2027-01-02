import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWish } from '@/sdk';
import { Button, Code, FaultNotice, Field, Form, Section, State, TextInput, View } from '@/ui';
import type { PreviewName } from './types.ts';

/** The public name under which previews are shared. It has to differ from the one of NOVA (PRV-R1). */
export function Name() {
  const t = useT('prv');
  const owner = useCan('server.connection');
  const state = useWish<PreviewName>('previews.name.get', {}, { keep: true, everyMs: 10_000 });
  const [edit, setEdit] = useState(false);
  const [name, setName] = useState('');
  const set = useAction<{ name: string }, PreviewName>('previews.name.set', {
    faults: 'inline', invalidate: 'previews.name.get', onDone: () => setEdit(false),
    ask: (i) => ({ title: t(i.name ? 'name.ask' : 'name.askOff', { name: i.name }), body: t(i.name ? 'name.askBody' : 'name.askOffBody'), verb: t(i.name ? 'name.save' : 'name.off'), keep: t('name.keep') }),
  });
  return (
    <Section title={t('name.title')} description={t('name.what')}>
      <View state={state} skeleton="text">
        {(n) => (edit || (!n.name && owner)) ? (
          <Form submit={t('name.save')} busy={set.busy} fault={set.fault} onCancel={n.name ? () => setEdit(false) : undefined} onSubmit={() => set.run({ name: name.trim() })}>
            <Field label={t('name.field')} hint={t('name.hint')} required check={() => (name && !/^[^\s/:@]+\.[^\s/:@]+$/.test(name.trim()) ? t('name.wrong') : null)}><TextInput mono value={name} onChange={setName} /></Field>
          </Form>
        ) : n.name ? (
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center gap-3"><Code>{n.name}</Code><State tone={n.ready ? 'success' : 'warning'}>{t(n.ready ? 'name.ready' : 'name.waiting')}</State></div>
            {n.problem ? <FaultNotice fault={n.problem} /> : !n.ready && <p>{t('name.waitingWhat')}</p>}
            {set.fault && <FaultNotice fault={set.fault} />}
            {owner && (
              <div className="flex flex-wrap gap-2">
                <Button onClick={() => { setName(n.name); setEdit(true); }}>{t('name.change')}</Button>
                <Button busy={set.busy} onClick={() => set.run({ name: '' })}>{t('name.off')}</Button>
                <Button variant="quiet" onClick={() => openApp('domains')}>{t('name.domains')}</Button>
              </div>
            )}
          </div>
        ) : <p>{t('share.nameAsk')}</p>}
      </View>
    </Section>
  );
}
