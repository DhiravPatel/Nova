import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Dialog, Field, Form, Notice, Page, Select, State, Table, Time, Toolbar, View, type Column } from '@/ui';
import { FullControl, reasons } from './App.tsx';
import type { LinuxAccount, Person } from './types.ts';

export default function People() {
  const t = useT('iam');
  const people = useWish<Person[]>('prm.people.list', {}, { on: ['person.*', 'identity.*'] });
  const [link, setLink] = useState<Person>();
  const columns: Column<Person>[] = [
    { id: 'name', header: t('people.name'), value: (p) => p.name },
    { id: 'rights', header: t('people.rights'), value: (p) => reasons(t, p.fullControl), width: 190, cell: (p) => (p.fullControl.length ? <State tone="warning">{t('full.short')}</State> : <State tone="neutral">{t(p.account ? 'people.ordinary' : 'people.missing')}</State>) },
    { id: 'account', header: t('people.account'), value: (p) => p.account, mono: true, width: 150 },
    { id: 'seen', header: t('people.seen'), value: (p) => p.seenAt, width: 130, hideBelow: 600, cell: (p) => (p.seenAt ? <Time at={p.seenAt} /> : t('people.never')) },
  ];
  return (
    <Page toolbar={<Toolbar label={t('tabs.people')}><p className="text-small text-soft">{t('people.about')}</p></Toolbar>}>
      <View state={people}>
        {(rows) => <Table label={t('tabs.people')} rows={rows} rowKey={(p) => p.id} columns={columns} summary={t('people.count', { count: rows.length })} onOpen={setLink} menu={([p]) => (p ? [{ label: t('people.link'), run: () => setLink(p) }] : [])} />}
      </View>
      {link && <Link person={link} onClose={() => setLink(undefined)} />}
    </Page>
  );
}

function Link({ person, onClose }: { person: Person; onClose: () => void }) {
  const t = useT('iam');
  const accounts = useWish<LinuxAccount[]>('prm.accounts.list', {});
  const [account, setAccount] = useState(person.account);
  const words = { name: person.name, account, previous: person.account };
  const link = useAction<{ person: string; name: string; account: string }, { account: string; previous: string }>('prm.account.link', {
    faults: 'inline', invalidate: ['prm.people.list', 'prm.accounts.list'], onDone: onClose,
    ask: () => ({ title: t('people.ask', words), body: t(person.account ? 'people.askBody' : 'people.askBodyNew', words), verb: t('people.submit'), keep: t('people.keep') }),
    done: (o) => t('people.done', { name: person.name, account: o.account }),
    undo: (o) => (o.previous ? { action: 'prm.account.link', input: { person: person.id, name: person.name, account: o.previous } } : null),
  });
  return (
    <Dialog open onClose={onClose} title={t('people.linkTitle', { name: person.name })}>
      <View state={accounts} skeleton="text">
        {(list) => {
          const chosen = list.find((a) => a.name === account);
          if (!list.length) return <Notice>{t('people.noAccounts')}</Notice>;
          return (
            <Form submit={t('people.submit')} busy={link.busy} fault={link.fault?.data?.['field'] === 'account' ? null : link.fault} onCancel={onClose} onSubmit={() => link.run({ person: person.id, name: person.name, account })}>
              <Field label={t('people.choose')} hint={t('people.chooseHint')} required error={link.fault?.data?.['field'] === 'account' ? link.fault.message : undefined}>
                <Select value={account} onChange={setAccount} options={list.map((a) => ({ value: a.name, label: a.name, hint: [a.fullName, a.usedBy && t('people.usedBy', { name: a.usedBy }), a.fullControl.length ? t('full.short') : ''].filter(Boolean).join(' · ') || undefined }))} />
              </Field>
              {chosen && <FullControl account={chosen.name} why={chosen.fullControl}>{t('people.fullBody')}</FullControl>}
            </Form>
          );
        }}
      </View>
    </Dialog>
  );
}
