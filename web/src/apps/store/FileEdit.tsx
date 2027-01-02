import { useState } from 'react';
import { useT } from '@/i18n';
import { notify, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { CodeBlock, Dialog, DialogView, Disclosure, Form, JobProgress, TextArea } from '@/ui';
import type { AppDetail, AppFile, Done } from './types.ts';

/** The own changes of a person in the file of an application. Updates keep them. */
export function FileEdit({ a, onClose }: { a: AppDetail; onClose: () => void }) {
  const t = useT('app');
  const state = useWish<AppFile>('store.file', { app: a.id });
  const [text, setText] = useState<string>();
  const run = useRun<{ app: string; name: string; file: string; mark: string }, Done>('store.file.set', () => { notify({ tone: 'success', text: t('file.done') }); onClose(); }, () => ({ title: t('file.ask', { name: display(a.name) }), body: t('file.askBody'), verb: t('file.apply'), keep: t('file.leave') }));
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('file.titleOf', { name: display(a.name) })} description={t('file.about')}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <DialogView state={state} skeleton="text">
          {(d) => (
            <Form submit={t('file.apply')} busy={run.busy} fault={run.fault} onCancel={onClose} disabledReason={(text ?? d.file) === d.file ? t('file.same') : undefined} onSubmit={() => run.go({ app: a.id, name: a.name, file: text ?? d.file, mark: d.mark })}>
              <TextArea label={t('file.title')} mono rows={18} value={text ?? d.file} onChange={setText} />
              <p className="text-small text-soft">{t('file.secrets')}</p>
              <Disclosure title={t('file.own')}><CodeBlock label={t('file.own')} text={d.own} /></Disclosure>
              {d.file !== d.base && <Disclosure title={t('file.base')}><CodeBlock label={t('file.base')} text={d.base} /></Disclosure>}
            </Form>
          )}
        </DialogView>
      )}
    </Dialog>
  );
}
