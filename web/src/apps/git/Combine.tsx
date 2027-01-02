import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useRun, useWindow, useWish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Choice, CodeBlock, Dialog, Field, Form, JobProgress, Notice, Segmented, TextArea, Time, View } from '@/ui';
import { AuthorDialog } from './dialogs.tsx';
import type { Combined, CombineLook, Conflict, How, Part, Side, Status, Where } from './types.ts';

const hows: How[] = ['merge', 'on-top', 'squash'];
const all = ['git.status', 'git.branches', 'git.history', 'git.points', 'git.asides', 'git.diff', 'git.conflict', 'git.news'];

/** Two lines of work become one. The preview changes nothing. */
export function CombineDialog({ where, branch, first = 'merge', onClose }: { where: Where; branch: string; first?: How; onClose: () => void }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const [how, setHow] = useState<How>(first);
  const [message, setMessage] = useState('');
  const look = useWish<CombineLook>('git.combine.look', { ...where, branch, how }, { keep: true });
  const [out, setOut] = useState<Combined>();
  const go = useRun<Record<string, unknown>, Combined>('git.combine', (o) => {
    setOut(o);
    if (o.open > 0) { onClose(); setParams({ tab: undefined, file: undefined }); }
  });
  const back = useAction<Where & { point: string }>('git.restore', { invalidate: all, done: () => t('points.done'), onDone: onClose });
  const send = (anyway?: boolean) => go.go({ ...where, branch, how, ...(look.data?.unsaved && { aside: true }), ...(how !== 'on-top' && message.trim() && { message: message.trim() }), ...(anyway && { anyway }) });
  const f = go.fault;
  if (f?.code === 'GIT-04-E2') return <AuthorDialog onDone={() => send()} onClose={go.clear} />;
  return (
    <Dialog open size="large" onClose={onClose} title={t('combine.title', { branch: display(branch) })}>
      {out && !out.open ? (
        <Finished out={out} onClose={onClose} />
      ) : f?.code === 'GIT-07-E2' ? (
        <CheckFailed fault={f} back={(point) => back.run({ ...where, point })} onClose={onClose} />
      ) : (
        <View state={look} skeleton="text">
          {(l) => (
            <Form submit={t('combine.go')} busy={go.busy} fault={f?.code === 'GIT-06-E2' ? null : f} disabledReason={l.count === 0 ? t('combine.nothing') : undefined} onCancel={onClose} onSubmit={() => send()}>
              <p>{t('combine.look', { count: l.count, branch: display(l.branch), into: display(l.into) })}</p>
              {f?.code === 'GIT-06-E2' && <Notice tone="warning" title={f.message} action={{ label: t('branch.anyway'), run: () => send(true) }}>{t('combine.serves')}</Notice>}
              {l.known ? (l.conflicts.length > 0
                ? <Notice tone="warning" title={t('combine.conflicts', { count: l.conflicts.length })}><ul className="list-disc ps-5 font-mono">{l.conflicts.slice(0, 20).map((c) => <li key={c}>{display(c)}</li>)}</ul></Notice>
                : l.count > 0 && <Notice tone="success">{t('combine.clean')}</Notice>) : <p className="text-soft">{t('combine.unknown')}</p>}
              <Choice label={t('combine.how')} value={how} onChange={setHow} options={hows.map((h) => ({ value: h, label: t(`combine.hows.${h}`), hint: t(`combine.hint.${h}`) }))} />
              {how === 'on-top' && l.sent && <Notice tone="warning" title={t('combine.sent')}>{t('combine.sentBody')}</Notice>}
              {how !== 'on-top' && <Field label={t('combine.message')} hint={t('combine.messageHint')}><TextArea rows={2} value={message} onChange={setMessage} /></Field>}
              {l.unsaved > 0 && <p className="text-small text-soft">{t('combine.unsaved', { count: l.unsaved })}</p>}
              {go.job && <JobProgress job={go.job} />}
            </Form>
          )}
        </View>
      )}
    </Dialog>
  );
}

function Finished({ out, onClose }: { out: Combined; onClose: () => void }) {
  const t = useT('git');
  return (
    <div className="flex flex-col gap-3">
      <Notice tone="success" title={out.commit === out.before ? t('combine.nothing') : t('combine.done', { count: out.count })}>{out.check === 'passed' ? t('combine.passed') : out.check === 'unknown' ? t('combine.unchecked') : undefined}</Notice>
      {out.stayed && <Notice tone="warning">{t('combine.stayed')}</Notice>}
      <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('close')}</Button></div>
    </div>
  );
}

function CheckFailed({ fault, back, onClose }: { fault: Fault; back: (point: string) => unknown; onClose: () => void }) {
  const t = useT('git');
  const point = fault.data?.['point'];
  return (
    <div className="flex flex-col gap-3">
      <Notice tone="danger" title={fault.message}>{t('combine.failedBody')}</Notice>
      {fault.detail && <CodeBlock wrap label={t('combine.output')} text={fault.detail} />}
      <div className="flex flex-wrap justify-end gap-2">
        {typeof point === 'string' && point && <Button onClick={() => back(point)}>{t('combine.back')}</Button>}
        <Button variant="primary" onClick={onClose}>{t('combine.correct')}</Button>
      </div>
    </div>
  );
}

/** Shown as long as a step waits: what is open, and the two ways out. */
export function Unfinished({ where, status }: { where: Where; status: Status }) {
  const t = useT('git');
  const [failed, setFailed] = useState(false);
  const [naming, setNaming] = useState(false);
  const finish = useRun<Where, Combined>('git.combine.finish', () => undefined);
  const cancel = useAction<Where, { point?: string }>('git.combine.cancel', {
    invalidate: all, done: () => t('combine.cancelled'), undo: undefined,
  });
  const back = useAction<Where & { point: string }>('git.restore', { invalidate: all, done: () => t('points.done'), onDone: () => finish.clear() });
  const open = status.open ?? 0;
  const f = finish.fault;
  const go = () => finish.go(where);
  if (!status.doing && open === 0) return f?.code === 'GIT-07-E2' ? (
    <div className="border-b border-line p-(--pad)"><Notice tone="danger" title={f.message} onClose={finish.clear} action={{ label: t('combine.output'), run: () => setFailed(true) }}>{t('combine.failedBody')}</Notice>
      {failed && <Dialog open size="large" onClose={() => setFailed(false)} title={f.message}><CheckFailed fault={f} back={(point) => back.run({ ...where, point })} onClose={() => setFailed(false)} /></Dialog>}
    </div>
  ) : null;
  return (
    <div className="border-b border-line p-(--pad)">
      <Notice tone="warning" title={status.doing ? t(`doing.${status.doing}`) : t('doing.aside')}>
        <p>{t('doing.open', { count: open })}</p>
        {f && f.code !== 'GIT-04-E2' && <p role="alert" className="text-danger">{f.message} {f.next}</p>}
        {status.doing && (
          <div className="mt-2 flex flex-wrap gap-2">
            <Button small variant="primary" busy={finish.busy} disabledReason={open ? t('doing.first') : undefined} onClick={go}>{t('doing.finish')}</Button>
            <Button small busy={cancel.busy} onClick={() => cancel.run(where)}>{t('doing.cancel')}</Button>
          </div>
        )}
      </Notice>
      {(naming || f?.code === 'GIT-04-E2') && <AuthorDialog onDone={go} onClose={() => { setNaming(false); finish.clear(); }} />}
    </div>
  );
}

type Take = 'mine' | 'theirs' | 'both' | 'hand';
const takes: Take[] = ['mine', 'theirs', 'both', 'hand'];

/** One file with two versions: each place is decided on its own. */
export function ConflictView({ where, path, root, files, onPath }: { where: Where; path: string; root: string; files: string[]; onPath: (p: string | undefined) => void }) {
  const t = useT('git');
  const state = useWish<Conflict>('git.conflict', { ...where, path }, { on: 'file.*', keep: false });
  const [chosen, setChosen] = useState<Readonly<Record<number, { take: Take; text?: string }>>>({});
  const next = (left: string[]) => { setChosen({}); onPath(left[0]); };
  const solve = useAction<Record<string, unknown>, { left: string[] }>('git.conflict.solve', { faults: 'inline', invalidate: all, done: (o) => (o.left.length ? t('solve.next', { count: o.left.length }) : t('solve.last')), onDone: (o) => next(o.left), undo: () => ({ action: 'git.conflict.reopen', input: { ...where, path } }) });
  const relock = useRun<Where & { path: string }, { left: string[] }>('git.conflict.relock', (o) => next(o.left));
  const c = state.data;
  const done = c ? c.sections.filter((s) => s.n > 0 && chosen[s.n]).length : 0;
  const whole = (take: 'mine' | 'theirs' | 'hand') => c && solve.run({ ...where, path, version: c.version, take });
  const fault = solve.fault ?? relock.fault;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-(--pad) py-2">
        <Button small variant="quiet" onClick={() => onPath(undefined)}>{t('file.back')}</Button>
        <strong className="min-w-0 flex-1 truncate font-mono text-small" title={display(path)}>{display(path)}</strong>
        <span className="text-small text-soft">{t('solve.left', { count: files.length })}</span>
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-(--pad)">
        {fault && <div className="mb-3"><Notice tone="danger" title={fault.message} onClose={() => { solve.clear(); relock.clear(); }}>{fault.next}</Notice></div>}
        {relock.job && <JobProgress job={relock.job} />}
        <View state={state} skeleton="text">
          {(x) => (
            <div className="flex flex-col gap-3">
              <div className="grid gap-2 @min-[560px]:grid-cols-2"><About title={t('solve.mine')} side={x.mine} /><About title={t('solve.theirs')} side={x.theirs} /></div>
              {x.lock && <Notice tone="info" title={t('solve.lock')} action={where.project && path === 'package-lock.json' ? { label: t('solve.relock'), run: () => relock.go({ ...where, path }) } : undefined}>{t('solve.lockBody')}</Notice>}
              {x.kind === 'text' ? <>
                <div className="flex flex-wrap items-center gap-2"><span className="text-small text-soft">{t('solve.whole')}</span><Button small onClick={() => whole('mine')}>{t('solve.allMine')}</Button><Button small onClick={() => whole('theirs')}>{t('solve.allTheirs')}</Button>
                  <Button small onClick={() => openApp('editor', { path: `${root}/${path}` })}>{t('solve.editor')}</Button><Button small onClick={() => whole('hand')}>{t('solve.edited')}</Button></div>
                {x.sections.map((s, i) => (s.n ? <Place key={i} part={s} total={x.total} value={chosen[s.n]} onChange={(v) => setChosen((m) => ({ ...m, [s.n]: v }))} /> : <Same key={i} text={s.same ?? ''} />))}
                <div className="sticky bottom-0 flex flex-wrap items-center gap-3 border-t border-line bg-raised py-2">
                  <span className="min-w-0 flex-1" role="status">{t('solve.progress', { done, total: x.total })}</span>
                  <Button variant="primary" busy={solve.busy} disabledReason={done < x.total ? t('solve.more') : undefined} onClick={() => solve.run({ ...where, path, version: x.version, choices: Object.entries(chosen).map(([n, v]) => ({ n: Number(n), take: v.take, ...(v.take === 'hand' && { text: v.text ?? '' }) })) })}>{t('solve.go')}</Button>
                </div>
              </> : (
                <div className="flex flex-col gap-3">
                  <p className="font-semibold">{t(`solve.kind.${x.kind}`, { mine: display(x.mine.author ?? x.mine.name), theirs: display(x.theirs.author ?? x.theirs.name) })}</p>
                  <div className="flex flex-wrap gap-2"><Button onClick={() => whole('mine')}>{t(x.kind === 'mine-gone' ? 'solve.keepGone' : 'solve.keepMine')}</Button><Button onClick={() => whole('theirs')}>{t(x.kind === 'theirs-gone' ? 'solve.keepGone' : 'solve.keepTheirs')}</Button></div>
                </div>
              )}
            </div>
          )}
        </View>
      </div>
    </div>
  );
}

function About({ title, side }: { title: string; side: Side }) {
  return (
    <div className="rounded-md border border-line p-2">
      <p><strong>{title}</strong> <Badge>{display(side.name)}</Badge></p>
      {side.subject && <p className="truncate" title={display(side.subject)}>{display(side.subject)}</p>}
      {side.author && <p className="text-small text-soft">{display(side.author)} {side.at && <Time at={side.at} />}</p>}
    </div>
  );
}

function Same({ text }: { text: string }) {
  const t = useT('git');
  const [open, setOpen] = useState(false);
  const lines = text.replace(/\n$/, '').split('\n');
  const short = lines.length > 8 && !open;
  return (
    <div>
      <pre className="overflow-x-auto px-2 text-small text-soft">{(short ? [...lines.slice(0, 3), '…', ...lines.slice(-3)] : lines).map(display).join('\n')}</pre>
      {short && <Button small variant="quiet" onClick={() => setOpen(true)}>{t('solve.same', { count: lines.length })}</Button>}
    </div>
  );
}

function Place({ part, total, value, onChange }: { part: Part; total: number; value?: { take: Take; text?: string }; onChange: (v: { take: Take; text?: string }) => void }) {
  const t = useT('git');
  const text = (s: string | undefined) => (s ? s.replace(/\n$/, '').split('\n').map(display).join('\n') : t('solve.empty'));
  const start = () => value?.text ?? (part.mine ?? '') + (part.theirs ?? '');
  return (
    <section aria-label={t('solve.place', { n: part.n, total })} className={`rounded-md border p-2 ${value ? 'border-success' : 'border-warning'}`}>
      <div className="mb-2 flex flex-wrap items-center gap-2"><strong>{t('solve.place', { n: part.n, total })}</strong>
        <Segmented label={t('solve.take', { n: part.n })} value={(value?.take ?? '') as Take} onChange={(take) => onChange({ take, ...(take === 'hand' && { text: start() }) })} options={takes.map((v) => ({ value: v, label: t(`solve.takes.${v}`) }))} /></div>
      <div className="grid gap-2 @min-[560px]:grid-cols-2">
        <pre tabIndex={0} aria-label={t('solve.mine')} className={`overflow-auto rounded-sm p-2 text-small ${value && (value.take === 'mine' || value.take === 'both') ? 'bg-success/10' : 'bg-sunken'}`}>{text(part.mine)}</pre>
        <pre tabIndex={0} aria-label={t('solve.theirs')} className={`overflow-auto rounded-sm p-2 text-small ${value && (value.take === 'theirs' || value.take === 'both') ? 'bg-success/10' : 'bg-sunken'}`}>{text(part.theirs)}</pre>
      </div>
      {part.base !== undefined && part.base !== '' && <details className="mt-1"><summary className="cursor-pointer text-small text-soft">{t('solve.base')}</summary><pre className="overflow-auto p-2 text-small">{text(part.base)}</pre></details>}
      {value?.take === 'hand' && <div className="mt-2"><Field label={t('solve.result', { n: part.n })}><TextArea mono rows={6} value={value.text ?? ''} onChange={(v) => onChange({ take: 'hand', text: v })} /></Field></div>}
    </section>
  );
}
