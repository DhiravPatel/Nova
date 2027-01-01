import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openObject, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, LinkButton, Notice, Section, Time, View } from '@/ui';
import type { Spare, Trashed, Usage, Use } from './types.ts';

const key = (i: Spare) => `${i.kind} ${i.id}`;

/** What nobody uses, and the trash where it stays for a week (RUN-06). */
export function Unused() {
  const t = useT('prj');
  const state = useWish<Usage>('runtimes.unused', {}, { on: ['runtime.*', 'project.*'], keep: true });
  const fresh = { invalidate: ['runtimes.unused', 'runtimes.list', 'runtimes.support'] };
  const [off, setOff] = useState<string[]>([]);
  const [on, setOn] = useState<string[]>([]);
  const back = useAction<{ id: string }, Trashed>('runtimes.trash.return', { ...fresh, done: (o) => t('unused.back', { name: o.name }) });
  const empty = useAction<{ id?: string }, { freed: number }>('runtimes.trash.empty', { ...fresh, done: (o) => t('runtimes.cleared', { size: format.bytes(o.freed) }) });
  const remove = useAction<{ items: { kind: string; id: string }[] }, { items: Trashed[]; size: number; freed: number }>('runtimes.unused.remove', {
    ...fresh, faults: 'inline', onDone: () => { setOff([]); setOn([]); },
    done: (o) => (o.items.length ? t('unused.done', { count: o.items.length, size: format.bytes(o.size) }) : t('runtimes.cleared', { size: format.bytes(o.freed) })),
    undo: (o) => (o.items.length === 1 ? { action: 'runtimes.trash.return', input: { id: o.items[0]!.id } } : null),
  });
  const may = can('runtimes.install');
  // The certain ones are chosen from the start, the others only by hand.
  const chosen = (i: Spare) => (i.state === 'unused' ? !off.includes(key(i)) : on.includes(key(i)));
  const choose = (i: Spare, v: boolean) => {
    const [set, add] = i.state === 'unused' ? [setOff, !v] : [setOn, v];
    set((l) => (add ? [...l, key(i)] : l.filter((x) => x !== key(i))));
  };
  const user = remove.fault?.code === 'RUN-06-E1' ? (remove.fault.data as unknown as Use) : undefined;
  return (
    <Section title={t('unused.title')} description={t('unused.body')}>
      <View state={state} skeleton="text">
        {(u) => {
          const spare = u.items.filter((i) => i.state !== 'used');
          const picked = spare.filter(chosen);
          return (
            <div className="flex flex-col gap-4">
              {remove.fault && <Notice tone="danger" title={remove.fault.message} onClose={remove.clear} {...(user?.kind === 'project' && user.id && { action: { label: t('open'), run: () => openObject({ kind: 'project', id: user.id!, name: user.name }) } })}>{remove.fault.next}</Notice>}
              {spare.length === 0 && <p className="text-soft">{t('unused.none')}</p>}
              {(['unused', 'perhaps'] as const).map((s) => {
                const l = spare.filter((i) => i.state === s);
                return l.length > 0 && (
                  <fieldset key={s} className="flex flex-col gap-1">
                    <legend className="font-semibold">{t(`unused.${s}`)}</legend>
                    {s === 'perhaps' && <p className="text-small text-soft">{t('unused.perhapsBody')}</p>}
                    {l.map((i) => <Checkbox key={key(i)} checked={chosen(i)} onChange={(v) => choose(i, v)} label={`${t(`unused.kind.${i.kind}`, { name: display(i.name) })}, ${format.bytes(i.size)}`}
                      hint={[i.why && t(`unused.why.${i.why}`), i.kind === 'store' ? t('unused.storeHint') : i.lastUse ? t('unused.last', { day: format.date(i.lastUse) }) : t('unused.unknown')].filter(Boolean).join(' ')} />)}
                  </fieldset>
                );
              })}
              {may && spare.length > 0 && <div><Button busy={remove.busy} disabledReason={picked.length ? undefined : t('unused.pick')} onClick={() => remove.run({ items: picked.map(({ kind, id }) => ({ kind, id })) })}>{t('unused.go', { size: format.bytes(picked.reduce((n, i) => n + i.size, 0)) })}</Button></div>}
              {u.items.some((i) => i.users.length > 0) && (
                <ul className="flex flex-col gap-1" aria-label={t('unused.used')}>
                  {u.items.filter((i) => i.users.length > 0).map((i) => (
                    <li key={key(i)} className="text-small">{t('unused.usedBy', { name: display(i.name) })} {i.users.map((x, n) => <span key={`${x.kind} ${x.id ?? x.name}`}>{n > 0 && ', '}{x.kind === 'project' && x.id ? <LinkButton onClick={() => openObject({ kind: 'project', id: x.id!, name: x.name })}>{display(x.name)}</LinkButton> : t(`unused.user.${x.kind}`, { name: display(x.name) })}</span>)}</li>
                  ))}
                </ul>
              )}
              {u.trash.length > 0 && (
                <div>
                  <h3 className="mb-1 font-semibold">{t('unused.trash')}</h3>
                  <ul className="flex flex-col gap-2">
                    {u.trash.map((x) => (
                      <li key={x.id} className="flex flex-wrap items-center gap-3">
                        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{display(x.name)}, {format.bytes(x.size)} <span className="text-small text-soft">{t('unused.until')} <Time at={x.until} as="date" /></span></span>
                        {may && <><Button small busy={back.busy} onClick={() => back.run({ id: x.id })}>{t('unused.return')}</Button><Button small variant="quiet" busy={empty.busy} onClick={() => empty.run({ id: x.id })}>{t('unused.delete')}</Button></>}
                      </li>
                    ))}
                  </ul>
                  {may && <div className="mt-2"><Button small busy={empty.busy} onClick={() => empty.run({})}>{t('unused.empty', { size: format.bytes(u.trash.reduce((n, x) => n + x.size, 0)) })}</Button></div>}
                </div>
              )}
            </div>
          );
        }}
      </View>
    </Section>
  );
}
