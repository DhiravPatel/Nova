import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { CodeBlock, Dialog, Disclosure, Field, Form, Notice, PasswordInput, TextInput } from '@/ui';
import type { Link, Linked, LinkIn } from './types.ts';

export const useLink = () => useWish<Linked>('cloud.link.get', {}, { keep: true });

/** Takes the access data once. They go to Secrets and are never shown again (CLD-03). */
export function LinkDialog({ data, onClose }: { data: Linked; onClose: () => void }) {
  const t = useT('cld');
  const aws = data.provider === 'aws';
  const [token, setToken] = useState('');
  const [key, setKey] = useState('');
  const [secret, setSecret] = useState('');
  const go = useAction<LinkIn, Link>('cloud.link.set', { faults: 'inline', invalidate: ['cloud.*'], onDone: onClose, done: (l) => t('link.done', { name: l.name }) });
  return (
    <Dialog open onClose={onClose} title={t('link.to', { name: data.name })} description={t('link.toWhat')} sticky>
      <Form submit={t('link.go')} busy={go.busy} fault={go.fault} onCancel={onClose}
        onSubmit={() => go.run({ provider: data.provider, ...(aws ? { key: key.trim(), secret: secret.trim() } : { token: token.trim() }) })}>
        <div>
          <p className="font-semibold">{t('link.steps')}</p>
          <ol className="list-decimal pl-5">{[1, 2, 3].map((n) => <li key={n}>{t(`link.step.${data.provider}.${n}`)}</li>)}</ol>
        </div>
        {data.wide && <Notice tone="warning" title={t('link.wide')}>{t('link.wideWhat')}</Notice>}
        {data.rights && (
          <Disclosure title={t('link.rights')} open>
            <p className="mb-2">{t('link.rightsWhat')}</p>
            <CodeBlock label={t('link.rights')} text={data.rights} />
            <ul className="mt-2 text-small">{data.lines.map((l) => <li key={l.name}><span className="font-mono [overflow-wrap:anywhere]">{l.name}</span>: {t(`link.for.${l.for}`)}</li>)}</ul>
          </Disclosure>
        )}
        {aws ? (
          <>
            <Field label={t('link.key')} required><TextInput value={key} onChange={setKey} mono autoComplete="off" /></Field>
            <Field label={t('link.secret')} hint={t('link.once')} required><PasswordInput value={secret} onChange={setSecret} autoComplete="off" /></Field>
          </>
        ) : <Field label={t('link.token')} hint={t('link.once')} required><PasswordInput value={token} onChange={setToken} autoComplete="off" /></Field>}
        <p className="text-small text-soft">{t('link.server', { server: data.server })}</p>
      </Form>
    </Dialog>
  );
}
