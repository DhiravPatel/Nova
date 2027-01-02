import { CircleCheck, Info, OctagonX, TriangleAlert, Undo2, X } from 'lucide-react';
import { lazy, Suspense, useEffect, useRef, useState } from 'react';
import { accessDialog } from '@/sdk/access.ts';
import { notifyFault } from '@/sdk/action.ts';
import { dismissNotice, notices, type ShownNotice } from '@/sdk/notices.ts';
import { questions, type Question } from '@/sdk/questions.ts';
import { help, openHelp } from '@/sdk/help.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, toneText, useCore } from '@/ui/base.ts';
import { Button, CodeBlock, CommandBehind, Dialog, Disclosure, Field, IconButton, TextInput } from '@/ui';
import { IdentityCheck } from '@/gate/identity.tsx';
import { AlsoHere } from './Here.tsx';

const AccessDialogs = lazy(() => import('./Access.tsx'));

/** Short messages at the edge. They wait while somebody points at them or is inside with the keyboard. */
export function Notices() {
  const c = useCore();
  const list = useStore(notices);
  return (
    <div data-notices="" role="region" aria-label={c('notice.region')} aria-live="polite" className="pointer-events-none fixed right-3 bottom-[calc(var(--foot)+0.75rem)] z-(--z-notice) flex w-96 max-w-[calc(100vw-1.5rem)] flex-col gap-2">
      {list.map((n) => <NoticeCard key={n.id} notice={n} />)}
    </div>
  );
}
const icon = { neutral: Info, info: Info, success: CircleCheck, warning: TriangleAlert, danger: OctagonX };

function NoticeCard({ notice: n }: { notice: ShownNotice }) {
  const c = useCore();
  const tone = n.tone ?? 'neutral';
  const Icon = icon[tone];
  const [held, setHeld] = useState(false);
  const helps = useStore(help, (h) => !!h);
  const learning = useStore(help, (h) => !!h?.learning);
  const left = useRef(n.forMs);
  useEffect(() => {
    if (!n.forMs || held) return;
    const from = Date.now();
    const t = setTimeout(() => dismissNotice(n.id), left.current);
    return () => {
      clearTimeout(t);
      left.current = Math.max(1500, left.current - (Date.now() - from));
    };
  }, [n.id, n.forMs, held]);
  return (
    <div role={tone === 'danger' ? 'alert' : undefined} onPointerEnter={() => setHeld(true)} onPointerLeave={() => setHeld(false)} onFocus={() => setHeld(true)} onBlur={() => setHeld(false)}
      className="rise pointer-events-auto relative flex items-start gap-2.5 overflow-hidden rounded-md bg-raised p-3 shadow-layer">
      <Icon size={18} aria-hidden className={cx('mt-0.5', toneText[tone])} />
      <div className="min-w-0 flex-1">
        <p className="[overflow-wrap:anywhere]">{n.text}</p>
        {n.body && <p className="mt-0.5 [overflow-wrap:anywhere] text-soft">{n.body}</p>}
        {n.detail && <Disclosure title={c('fault.number', { code: n.detail.split('\n')[0]! })}><CodeBlock text={n.detail} label={c('fault.number', { code: n.detail.split('\n')[0]! })} wrap maxHeight="8rem" />
          {helps && <Button small className="mt-2" onClick={() => { dismissNotice(n.id); openHelp({ error: n.detail!.split('\n')[0] }); }}>{c('help.lookUp')}</Button>}</Disclosure>}
        {learning && n.behind && <CommandBehind {...n.behind} />}
        {n.action && <Button small className="mt-2" onClick={() => { dismissNotice(n.id); void n.action!.run(); }}>{n.action.label}</Button>}
      </div>
      {n.undo && <Button small icon={Undo2} onClick={() => { dismissNotice(n.id); void Promise.resolve(n.undo!()).catch(notifyFault); }}>{c('notice.undo')}</Button>}
      <IconButton small plain icon={X} label={c('close')} onClick={() => dismissNotice(n.id)} />
    </div>
  );
}

/** Shows one open question at a time, never while somebody is typing in the middle of something else: questions only follow a click. */
export function Questions() {
  const q = useStore(questions, (l) => l[0]);
  const access = useStore(accessDialog, (d) => !!d);
  return <>{access && <Suspense><AccessDialogs /></Suspense>}{q && <OneQuestion q={q} />}</>;
}

function OneQuestion({ q }: { q: Question }) {
  return q.kind === 'identity' ? <IdentityCheck key={q.id} action={q.action} what={q.what} onDone={q.answer} /> : <AskDialog key={q.id} q={q} />;
}

function AskDialog({ q }: { q: Extract<Question, { kind: 'ask' }> }) {
  const c = useCore();
  const { ask: a, typed } = q;
  const [text, setText] = useState('');
  const [tried, setTried] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const behind = useStore(help, (h) => !!a.behind && !!h?.commands.includes(a.behind.action));
  const yes = () => {
    if (typed !== undefined && text.trim() !== typed) {
      setTried(true);
      return field.current?.focus();
    }
    q.answer('yes');
  };
  useEffect(() => (field.current ?? keep.current)?.focus(), []);
  return (
    <Dialog open alert onClose={() => q.answer('no')} title={a.title} description={a.body} footer={
      <>
        {/* The harmless way stands where a hand goes first; the dangerous one is never preselected. */}
        {a.other && <Button variant={a.other.danger ? 'danger' : 'normal'} className="sm:mr-auto" onClick={() => q.answer('other')}>{a.other.verb}</Button>}
        <Button ref={keep} onClick={() => q.answer('no')}>{a.keep ?? c('cancel')}</Button>
        <Button variant={a.danger ? 'danger' : 'primary'} onClick={yes}>{a.verb}</Button>
      </>
    }>
      {q.object && <AlsoHere name={q.object} />}
      {(a.losses?.length || typed !== undefined || behind) && (
        <div className="flex flex-col gap-4">
          {!!a.losses?.length && (
            <div>
              <p className="mb-1 font-semibold">{c('confirm.gone')}</p>
              <ul className="max-h-48 divide-y divide-line overflow-y-auto rounded-md border border-line" tabIndex={0}>
                {a.losses.map((l) => (
                  <li key={l.name} className="px-3 py-1.5"><div className="flex justify-between gap-3"><span className="min-w-0 [overflow-wrap:anywhere]">{l.name}</span><span className="shrink-0 text-soft">{l.size}</span></div><p className="text-small text-soft">{l.copy ? c('confirm.copyExists', { copy: l.copy }) : c('confirm.noCopy')}</p></li>
                ))}
              </ul>
            </div>
          )}
          {typed !== undefined && (
            <Field label={c('confirm.type', { name: typed })} hint={c('confirm.typeHint')} required error={tried && text.trim() !== typed ? c('confirm.wrong', { name: typed }) : null}>
              {/* Enter does nothing here on purpose. */}
              <TextInput ref={field} mono value={text} onChange={setText} onEnter={() => {}} autoComplete="off" />
            </Field>
          )}
          {behind && <CommandBehind {...a.behind!} onLeave={() => q.answer('no')} />}
        </div>
      )}
    </Dialog>
  );
}
