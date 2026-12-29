import { ArrowLeft, Plus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Button, Code, CodeBlock, Dialog, Field, Form, IconButton, List, Notice, Page, Section, Table, TextInput, Time, Toolbar, View } from '@/ui';
import type { Hiding as All, Pattern, Trial } from './types.ts';

/** What is hidden in logs. Known kinds and stored secrets always are; own patterns can be added. */
export function Hiding({ back }: { back: () => void }) {
  const t = useT('log');
  const state = useWish<All>('logs.hiding', {}, { on: ['secret.*'] });
  const [open, setOpen] = useState(false);
  const remove = useAction<{ id: string }, Pattern>('logs.hiding.remove', { done: (p) => t('hiding.removed', { name: p.name }), undo: (p) => ({ action: 'logs.hiding.add', input: { name: p.name, expr: p.expr } }), invalidate: 'logs.hiding' });
  return (
    <Page toolbar={<Toolbar label={t('choose')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><h2 className="font-semibold">{t('hiding.title')}</h2></Toolbar>}>
      <View state={state} skeleton="text">
        {(d) => (
          <div className="p-(--pad)">
            <div className="mb-6"><Notice title={t('hiding.always')}>{t('hiding.alwaysBody')}</Notice></div>
            <Section title={t('hiding.finds')} description={t('hiding.findsBody')}>
              {d.finds.length ? <div className="h-64"><Table label={t('hiding.finds')} rows={d.finds} rowKey={(f) => `${f.source} ${f.kind}`} fileName="finds" columns={[
                { id: 'source', header: t('hiding.source'), value: (f) => f.source }, { id: 'kind', header: t('hiding.kind'), value: (f) => f.kind, width: 200 }, { id: 'last', header: t('hiding.last'), value: (f) => f.lastAt, width: 150, cell: (f) => <Time at={f.lastAt} /> },
              ]} /></div> : <p className="text-soft">{t('hiding.noFinds')}</p>}
            </Section>
            <Section title={t('hiding.own')} description={t('hiding.ownBody')} actions={<Button icon={Plus} onClick={() => setOpen(true)}>{t('hiding.add')}</Button>}>
              {d.patterns.length ? <List label={t('hiding.own')} items={d.patterns} itemKey={(p) => p.id} render={(p) => (
                <div className="flex flex-wrap items-center gap-2"><div className="min-w-0 flex-1"><span className="font-semibold">{p.name}</span> <Code>{p.expr}</Code></div><Button small busy={remove.busy} aria-label={t('hiding.removeName', { name: p.name })} onClick={() => void remove.run({ id: p.id })}>{t('hiding.remove')}</Button></div>
              )} /> : <p className="text-soft">{t('hiding.noOwn')}</p>}
            </Section>
          </div>
        )}
      </View>
      {open && <Add onClose={() => setOpen(false)} />}
    </Page>
  );
}

function Add({ onClose }: { onClose: () => void }) {
  const t = useT('log');
  const [name, setName] = useState('');
  const [expr, setExpr] = useState('');
  const [trial, setTrial] = useState<{ expr: string; result: Trial } | null>(null);
  const test = useAction<{ expr: string }, Trial>('logs.hiding.test', { faults: 'inline', onDone: (result, i) => setTrial({ expr: i.expr, result }) });
  const add = useAction<{ name: string; expr: string }>('logs.hiding.add', { faults: 'inline', invalidate: 'logs.hiding', done: (_, i) => t('hiding.added', { name: i.name }), onDone: onClose });
  const now = trial?.expr === expr ? trial.result : null;
  return (
    <Dialog open sticky onClose={onClose} title={t('hiding.add')} description={t('hiding.addBody')}>
      <Form submit={t('hiding.add')} busy={add.busy} fault={add.fault ?? test.fault} onCancel={onClose} onSubmit={() => void add.run({ name: name.trim(), expr })}>
        <Field label={t('hiding.name')} hint={t('hiding.nameHint')} required check={() => (name.trim().length < 2 ? t('hiding.nameShort') : null)}><TextInput value={name} onChange={setName} maxLength={40} /></Field>
        <Field label={t('hiding.expr')} hint={t('hiding.exprHint')} required check={() => (expr.length < 3 ? t('hiding.exprShort') : null)}><TextInput mono value={expr} onChange={setExpr} maxLength={500} /></Field>
        <div><Button busy={test.busy} disabledReason={expr.length < 3 ? t('hiding.exprShort') : undefined} onClick={() => void test.run({ expr })}>{t('hiding.test')}</Button></div>
        {now && (
          <Notice tone={now.allowed ? (now.hidden ? 'success' : 'info') : 'danger'} title={now.allowed ? t('hiding.result', { hidden: now.hidden, lines: now.lines }) : t('hiding.tooMuch', { percent: format.number(now.share * 100) })}>
            {!now.own && <p>{t('hiding.examples')}</p>}
            {now.examples.length > 0 && <div className="mt-2 text-ink"><CodeBlock text={now.examples.join('\n')} label={t('hiding.shown')} wrap maxHeight="10rem" /></div>}
          </Notice>
        )}
      </Form>
    </Dialog>
  );
}
