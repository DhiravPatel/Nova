import { Copy as CopyIcon, KeyRound, Printer } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { copyText, useAction } from '@/sdk';
import { Button, Dialog, Disclosure, Field, Form, Notice, PasswordInput, Select, TextArea, TextInput } from '@/ui';
import type { Key, MadeKey, Target } from './types.ts';

/** Makes a key, shows its twelve words once and asks for three of them. The words live only in this view. */
export function KeySteps({ known, change, onDone }: { known?: Key; change?: boolean; onDone?: () => void }) {
  const t = useT('bkp');
  const [made, setMade] = useState<MadeKey>();
  const [written, setWritten] = useState(false);
  const [password, setPassword] = useState('');
  const [again, setAgain] = useState(false);
  const [copied, setCopied] = useState(false);
  const [typed, setTyped] = useState<Record<string, string>>({});
  // The overview is asked only after the check: before it, this view must not disappear.
  const make = useAction<{ password?: string; change?: boolean }, MadeKey>('backups.key.make', {
    faults: 'inline', onDone: (k) => { setMade(k); setWritten(false); setAgain(false); setTyped({}); },
    ask: () => ({ title: t(change ? 'key.changeAsk' : 'key.makeAsk'), body: t(change ? 'key.changeBody' : 'key.makeBody'), verb: t('key.make') }),
  });
  const confirm = useAction<{ words: Record<string, string> }>('backups.key.confirm', { faults: 'inline', invalidate: 'backups.overview', done: () => t('key.confirmed'), onDone: () => { setMade(undefined); onDone?.(); } });
  const ask = made?.ask ?? (!change && !again && known && !known.confirmedAt ? known.ask : undefined);

  if (made && !written) {
    return (
      <div className="flex flex-col gap-4">
        <Notice tone="warning" title={t('key.once')}>{t('key.onceBody')}</Notice>
        <div data-print="" data-secret="" className="rounded-md border border-line bg-sunken p-4">
          <p className="mb-2 hidden font-semibold print:block">{t('key.words')}</p>
          <ol aria-label={t('key.words')} className="grid grid-cols-2 gap-x-6 gap-y-1 font-mono text-read min-[32rem]:grid-cols-3">{made.words.map((w, i) => <li key={i}><span className="mr-2 inline-block w-6 text-end text-soft">{i + 1}</span>{w}</li>)}</ol>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button icon={Printer} onClick={() => print()}>{t('key.print')}</Button>
          <Button icon={CopyIcon} onClick={async () => setCopied(await copyText(made.words.map((w, i) => `${i + 1} ${w}`).join('\n')))}>{t('key.copy')}</Button>
          <Button variant="primary" onClick={() => setWritten(true)}>{t('key.written')}</Button>
        </div>
        <p role="status" className="text-small text-soft">{copied && t('key.copied')}</p>
      </div>
    );
  }
  if (ask) {
    return (
      <div className="flex flex-col gap-4">
        <Form submit={t('key.check')} busy={confirm.busy} fault={confirm.fault} onSubmit={() => confirm.run({ words: Object.fromEntries(ask.map((n) => [String(n), (typed[n] ?? '').trim().toLowerCase()])) })}>
          <p>{t('key.checkBody')}</p>
          {ask.map((n) => <Field key={n} label={t('key.word', { n })} required><TextInput mono autoComplete="off" value={typed[n] ?? ''} onChange={(v) => setTyped((x) => ({ ...x, [n]: v }))} /></Field>)}
        </Form>
        <div><Button variant="quiet" onClick={() => (made ? setWritten(false) : setAgain(true))}>{t(made ? 'key.showAgain' : 'key.lost')}</Button></div>
      </div>
    );
  }
  return (
    <Form submit={t('key.make')} busy={make.busy} fault={make.fault} onSubmit={() => make.run({ ...(password && { password }), ...(change && { change }) })}>
      <ul className="list-disc pl-5">{['why', 'where', 'loss'].map((x) => <li key={x}>{t(`key.know.${x}`)}</li>)}</ul>
      <Disclosure title={t('key.more')}>
        <Field label={t('key.password')} hint={t('key.passwordHint')} check={() => (password && password.length < 8 ? t('key.passwordShort') : null)}><PasswordInput autoComplete="new-password" value={password} onChange={setPassword} /></Field>
      </Disclosure>
    </Form>
  );
}

export const ChangeKey = ({ onClose }: { onClose: () => void }) => {
  const t = useT('bkp');
  return <Dialog open sticky onClose={onClose} title={t('key.changeTitle')} description={t('key.changeBody')}><KeySteps change onDone={onClose} /></Dialog>;
};

/** Twelve words, and the password if there is one. */
function Words({ text, onText, password, onPassword, always }: { text: string; onText: (v: string) => void; password: string; onPassword: (v: string) => void; always: boolean }) {
  const t = useT('bkp');
  const count = text.trim().split(/\s+/).filter((x) => /\p{L}/u.test(x)).length;
  const field = <Field label={t('key.password')} hint={t('key.passwordIf')}><PasswordInput autoComplete="off" value={password} onChange={onPassword} /></Field>;
  return (
    <>
      <Field label={t('key.all')} hint={t('key.allHint')} required check={() => (count === 12 ? null : t('key.count', { count }))}><TextArea mono rows={3} value={text} onChange={onText} /></Field>
      {always ? field : <Disclosure title={t('key.withPassword')}>{field}</Disclosure>}
    </>
  );
}
const clean = (text: string) => text.trim().toLowerCase().split(/\s+/).filter((x) => /\p{L}/u.test(x)).join(' ');

/** A quiet proof that the note is still there and can be read. */
export function TryWords({ known, onClose }: { known: Key; onClose: () => void }) {
  const t = useT('bkp');
  const [text, setText] = useState('');
  const [password, setPassword] = useState('');
  const go = useAction<{ text: string; password?: string }>('backups.key.confirm', { faults: 'inline', invalidate: 'backups.overview', onDone: onClose, done: () => t('key.tried') });
  return (
    <Dialog open sticky onClose={onClose} title={t('key.tryTitle')} description={t('key.tryBody')}>
      <Form submit={t('key.check')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ text: clean(text), ...(password && { password }) })}>
        <Words text={text} onText={setText} password={password} onPassword={setPassword} always={known.password} />
      </Form>
    </Dialog>
  );
}

/** Opens copies of another server, or of this one before it was set up again. */
export function EnterWords({ targets, at, onClose, onDone }: { targets: Target[]; at?: Target; onClose: () => void; onDone?: () => void }) {
  const t = useT('bkp');
  const [target, setTarget] = useState((at ?? targets[0])?.id ?? '');
  const [text, setText] = useState('');
  const [password, setPassword] = useState('');
  // The overview may not know a target yet that was added a moment ago.
  const all = at && !targets.some((x) => x.id === at.id) ? [...targets, at] : targets;
  const go = useAction<{ text: string; password?: string; target: string }, { copies: number }>('backups.key.enter', {
    faults: 'inline', invalidate: ['backups.overview', 'backups.copies'], onDone: () => { onDone?.(); onClose(); }, done: (out) => t('key.entered', { count: out.copies }),
    ask: () => ({ title: t('key.enterAsk'), body: t('key.enterBody'), verb: t('key.enter') }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('key.enterTitle')} description={t('key.enterBody')}>
      <Form submit={t('key.enter')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ text: clean(text), target, ...(password && { password }) })}>
        <Field label={t('key.target')} required><Select value={target} onChange={setTarget} options={all.map((x) => ({ value: x.id, label: x.name, icon: KeyRound }))} /></Field>
        <Words text={text} onText={setText} password={password} onPassword={setPassword} always={false} />
      </Form>
    </Dialog>
  );
}
