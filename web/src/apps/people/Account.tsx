import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Dialog, DialogView, Field, Form, Notice, Select, TextInput } from '@/ui';
import type { LinuxAccount, Person } from './types.ts';
import { FullControl, reads } from './work.tsx';

/** Under which Linux account somebody works (PRM-02). */
export function LinkAccount({ person, onClose }: { person: Person; onClose: () => void }) {
  const t = useT('prm');
  const accounts = useWish<LinuxAccount[]>('prm.accounts.list', {});
  const [account, setAccount] = useState(person.account);
  const words = { name: person.name, account, previous: person.account };
  const link = useAction<{ person: string; name: string; account: string }, { account: string; previous: string }>('prm.account.link', {
    faults: 'inline', invalidate: reads, onDone: onClose,
    ask: () => ({ title: t('account.ask', words), body: t(person.account ? 'account.askBody' : 'account.askBodyNew', words), verb: t('account.submit'), keep: t('account.keep') }),
    done: (o) => t('account.done', { name: person.name, account: o.account }),
    undo: (o) => (o.previous ? { action: 'prm.account.link', input: { person: person.id, name: person.name, account: o.previous } } : null),
  });
  const wrong = link.fault?.data?.['field'] === 'account' ? link.fault : null;
  return (
    <Dialog open onClose={onClose} title={t('account.linkTitle', { name: person.name })}>
      <DialogView state={accounts} skeleton="text">
        {(list) => {
          const chosen = list.find((a) => a.name === account);
          if (!list.length) return <Notice>{t('account.noAccounts')}</Notice>;
          return (
            <Form submit={t('account.submit')} busy={link.busy} fault={wrong ? null : link.fault} onCancel={onClose} onSubmit={() => link.run({ person: person.id, name: person.name, account })}>
              <Field label={t('account.choose')} hint={t('account.chooseHint')} required error={wrong?.message}>
                <Select value={account} onChange={setAccount} options={list.map((a) => ({ value: a.name, label: a.name, hint: [a.fullName, a.usedBy && t('account.usedBy', { name: a.usedBy }), a.fullControl.length ? t('full.short') : ''].filter(Boolean).join(' · ') || undefined }))} />
              </Field>
              {chosen && <FullControl account={chosen.name} why={chosen.fullControl}>{t('account.fullBody')}</FullControl>}
            </Form>
          );
        }}
      </DialogView>
    </Dialog>
  );
}

const split = (s: string) => [...new Set(s.split(/[\s,]+/).filter(Boolean))];

/** The further groups of the Linux account. The whole list is sent, so it is only offered when the present one is known. */
export function GroupsDialog({ person, groups, onClose }: { person: Person; groups: string[]; onClose: () => void }) {
  const t = useT('prm');
  const [text, setText] = useState(groups.join(', '));
  const set = useAction<{ person: string; name: string; groups: string[] }, { groups: string[]; fullControl: string[] }>('prm.account.groups', {
    faults: 'inline', invalidate: reads, onDone: onClose, done: () => t('groups.done', { account: person.account }),
    ask: () => ({ title: t('groups.ask', { account: person.account }), body: t('groups.askBody'), verb: t('groups.submit'), keep: t('account.keep') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('groups.title', { account: person.account })}>
      <Form submit={t('groups.submit')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ person: person.id, name: person.name, groups: split(text) })}>
        <Field label={t('groups.label')} hint={t('groups.hint')}><TextInput mono value={text} onChange={setText} autoFocus autoComplete="off" /></Field>
        <Notice tone="warning">{t('groups.warning')}</Notice>
      </Form>
    </Dialog>
  );
}
