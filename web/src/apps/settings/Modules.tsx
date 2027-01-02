import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Badge, Button, Dialog, FaultNotice, Notice, Section, Segmented, View } from '@/ui';

type Is = 'on' | 'view' | 'off';
interface Module { code: string; state: Is; needs: string[]; background: 'stops' | 'goes-on' | 'nothing'; uses: number; last?: string; memory?: number; leftOut: boolean }
interface In { states: Record<string, Is> }

/** What changes together when one module changes: whoever needs it, or what it needs (SET-06-E1). */
export function together(all: Module[], code: string, to: Is): Record<string, Is> {
  const out: Record<string, Is> = { [code]: to };
  const now = (c: string) => out[c] ?? all.find((m) => m.code === c)?.state;
  for (let changed = true; changed;) {
    changed = false;
    for (const m of all) for (const n of m.needs) {
      if (now(m.code) === 'off' || now(n) !== 'off') continue;
      if (to === 'off') out[m.code] = 'off';
      else if (out[m.code]) out[n] = 'on';
      else continue;
      changed = true;
    }
  }
  return out;
}

export function ModulesPage() {
  const t = useT('settings');
  const state = useWish<{ modules: Module[] }>('settings.modules.get', {}, { on: 'module.switched', everyMs: 30_000 });
  const [ask, setAsk] = useState<{ code: string; to: Is; states: Record<string, Is> } | null>(null);
  const name = (code: string) => t(`modules.name.${code}`);
  const list = (codes: string[]) => format.list(codes.map(name));
  const set = useAction<In, { before: Record<string, Is> }>('settings.modules.set', {
    invalidate: 'settings.modules.get', faults: ask ? 'inline' : 'notice',
    done: (_, i) => t('modules.done', { names: list(Object.keys(i.states)), state: t(`modules.state.${Object.values(i.states)[0]!}`) }),
    undo: (out) => ({ action: 'settings.modules.set', input: { states: out.before } }),
    onDone: () => setAsk(null),
  });
  return (
    <Section title={t('groups.modules')} description={t('modules.body')}>
      <View state={state} skeleton="rows">
        {({ modules }) => {
          const choose = (code: string, to: Is) => {
            set.clear();
            const states = together(modules, code, to);
            if (Object.keys(states).length > 1) setAsk({ code, to, states });
            else void set.run({ states });
          };
          const others = ask ? Object.keys(ask.states).filter((c) => c !== ask.code) : [];
          return (
            <>
              {modules.some((m) => m.leftOut) && <div className="mb-3"><Notice tone="warning">{t('modules.leftOut', { names: list(modules.filter((m) => m.leftOut).map((m) => m.code)) })}</Notice></div>}
              {modules.map((m) => {
                const needed = modules.filter((x) => x.needs.includes(m.code) && x.state !== 'off').map((x) => x.code);
                return (
                  <div key={m.code} role="group" aria-label={name(m.code)} className="flex flex-wrap items-start justify-between gap-x-6 gap-y-2 border-b border-line px-3 py-4 last:border-0">
                    <div className="min-w-0 flex-1 basis-64">
                      <h3 className="flex flex-wrap items-center gap-2 font-semibold">{name(m.code)}{m.state !== 'on' && <Badge tone="info">{t(`modules.state.${m.state}`)}</Badge>}</h3>
                      <p className="text-small text-soft">
                        {m.uses ? t('modules.uses', { count: m.uses }) : t('modules.unused')}
                        {m.last && ` ${t('modules.last', { ago: format.ago(m.last) })}`}
                        {m.memory ? ` ${t('modules.memory', { size: format.bytes(m.memory, { binary: true }) })}` : ''}
                      </p>
                      {m.needs.length > 0 && <p className="text-small text-soft">{t('modules.needs', { names: list(m.needs) })}</p>}
                      {needed.length > 0 && <p className="text-small text-soft">{t('modules.neededBy', { names: list(needed) })}</p>}
                      {m.state !== 'on' && <p className="text-small text-soft">{t(m.state === 'view' ? 'modules.viewMeans' : `modules.background.${m.background}`)}</p>}
                    </div>
                    <Segmented label={t('modules.choose', { name: name(m.code) })} value={m.state} onChange={(v) => choose(m.code, v)} options={(['on', 'view', 'off'] as const).map((v) => ({ value: v, label: t(`modules.state.${v}`) }))} />
                  </div>
                );
              })}
              <p className="px-3 pt-4 text-small text-soft">{t('modules.always')}</p>
              {ask && (
                <Dialog open onClose={() => setAsk(null)} title={ask.to === 'off' ? t('modules.needed', { name: name(ask.code), others: list(others), count: others.length }) : t('modules.wants', { name: name(ask.code), others: list(others) })}
                  description={t(ask.to === 'off' ? 'modules.neededBody' : 'modules.wantsBody')}
                  footer={<>
                    <Button onClick={() => setAsk(null)}>{t('modules.keep')}</Button>
                    <Button variant="primary" autoFocus busy={set.busy} onClick={() => void set.run({ states: ask.states })}>{t(ask.to === 'off' ? 'modules.allOff' : 'modules.allOn', { count: others.length + 1 })}</Button>
                  </>}>
                  {set.fault && <FaultNotice fault={set.fault} />}
                </Dialog>
              )}
            </>
          );
        }}
      </View>
    </Section>
  );
}
