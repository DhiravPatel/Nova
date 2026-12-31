import { useState } from 'react';
import { useT } from '@/i18n';
import { can, useAction, useWish } from '@/sdk';
import { Choice, Disclosure, Field, Form, KeyValue, Page, PasswordInput, Section, TextArea, TextInput, View } from '@/ui';
import type { Authority } from './types.ts';

interface AuthorityIn extends Authority { keyMac?: string }

/** Who issues the certificates of all addresses (DOM-03). */
export function AuthorityPage() {
  const t = useT('dom');
  const state = useWish<Authority>('domains.authority.get', {});
  return (
    <Page padded>
      <div className="max-w-2xl">
        <Section title={t('authority.title')} description={t('authority.body')}>
          <View state={state} skeleton="text">{(d) => (can('domains.manage') ? <Fields key={JSON.stringify(d)} d={d} /> : (
            <KeyValue items={[{ label: t('authority.who'), value: t(`authority.${d.authority}`) }, ...(d.directory ? [{ label: t('authority.directory'), value: d.directory }] : []), { label: t('authority.contact'), value: d.contact || '–' }]} />
          ))}</View>
        </Section>
      </div>
    </Page>
  );
}

function Fields({ d }: { d: Authority }) {
  const t = useT('dom');
  const [authority, setAuthority] = useState(d.authority);
  const [directory, setDirectory] = useState(d.directory ?? '');
  const [root, setRoot] = useState(d.root ?? '');
  const [keyId, setKeyId] = useState(d.keyId ?? '');
  const [keyMac, setKeyMac] = useState('');
  const [contact, setContact] = useState(d.contact);
  const own = authority === 'own';
  const save = useAction<AuthorityIn>('domains.authority.set', { faults: 'inline', invalidate: 'domains.authority.get', done: () => t('authority.saved') });
  return (
    <Form submit={t('authority.save')} busy={save.busy} fault={save.fault} onSubmit={() => save.run({ authority, contact: contact.trim(), ...(own && { directory: directory.trim(), ...(root.trim() && { root: `${root.trim()}\n` }), ...(keyId.trim() && { keyId: keyId.trim() }), ...(keyMac && { keyMac: keyMac.trim() }) }) })}>
      <Field label={t('authority.who')} required><Choice label={t('authority.who')} value={authority} onChange={setAuthority} options={(['default', 'own'] as const).map((value) => ({ value, label: t(`authority.${value}`), hint: t(`authority.${value}Hint`) }))} /></Field>
      {own && (
        <>
          <Field label={t('authority.directory')} hint={t('authority.directoryHint')} required check={() => (directory.trim() && !/^https:\/\/[^\s/]+\S*$/i.test(directory.trim()) ? t('authority.directoryWrong') : null)}><TextInput mono type="url" value={directory} onChange={setDirectory} /></Field>
          <Field label={t('authority.root')} hint={t('authority.rootHint')} check={() => (root.trim() && !/^-----BEGIN CERTIFICATE-----[\s\S]+-----END CERTIFICATE-----$/.test(root.trim()) ? t('authority.rootWrong') : null)}><TextArea mono rows={5} value={root} onChange={setRoot} /></Field>
          <Disclosure title={t('authority.key')} open={!!d.keyId}>
            <div className="flex flex-col gap-4">
              <p className="text-soft">{t('authority.keyBody')}</p>
              <Field label={t('authority.keyId')}><TextInput mono autoComplete="off" value={keyId} onChange={setKeyId} /></Field>
              <Field label={t('authority.keyMac')} hint={d.keyId ? t('authority.keyStays') : undefined}><PasswordInput autoComplete="off" value={keyMac} onChange={setKeyMac} /></Field>
            </div>
          </Disclosure>
        </>
      )}
      <Field label={t('authority.contact')} hint={t('authority.contactHint')} check={() => (contact.trim() && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(contact.trim()) ? t('authority.contactWrong') : null)}><TextInput type="email" value={contact} onChange={setContact} autoComplete="email" /></Field>
    </Form>
  );
}
