import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Checkbox, Choice, Disclosure, Field, Form, IconButton, List, Notice, Page, Section, Table, TextArea, Time, Toolbar, View } from '@/ui';
import type { Guard as All, Policy } from './types.ts';

const strict: Policy = { others: 'strict', own: [], admins: 'ask', registries: [], fixed: false };

/** Which settings are allowed for whom, and what already breaks the rules. */
export function Guard({ back }: { back: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const manage = useCan('engine.manage');
  const state = useWish<All>('containers.guard', {}, { on: ['container.*', 'engine.*'], keep: true });
  const withdraw = useAction<{ container: string }>('containers.guard.withdraw', { done: () => t('guard.withdrawn'), onDone: () => state.retry() });
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><h2 className="font-semibold">{t('guard.title')}</h2></Toolbar>}>
      <View state={state} skeleton="text">
        {(d) => {
          const full = d.risky.filter((r) => r.findings.some((f) => f.critical) && r.status === 'running').length;
          return (
            <div className="p-(--pad)">
              <Section title={t('guard.risky')} description={t('guard.riskyBody')}>
                {full > 0 && <div className="mb-3"><Notice tone="warning" title={t('guard.full', { count: full })}>{t('guard.fullBody')}</Notice></div>}
                {d.risky.length ? <List label={t('guard.risky')} items={d.risky} itemKey={(r) => r.id} onOpen={(r) => setParams({ view: undefined, container: r.id, tab: 'rights' })} render={(r) => <span><span className="font-semibold">{r.name}</span> <span className="text-soft">{[...new Set(r.findings.filter((f) => f.others === 'refused').map((f) => t(`rule.${f.rule as 'privileged'}.title`)))].join(', ')}</span></span>} /> : <p className="text-soft">{t('guard.noRisky')}</p>}
              </Section>
              <Section title={t('guard.exceptions')} description={t('guard.exceptionsBody')}>
                {d.exceptions.length ? (
                  <List label={t('guard.exceptions')} items={d.exceptions} itemKey={(x) => x.container} render={(x) => (
                    <div className="flex flex-wrap items-center gap-2"><div className="min-w-0 flex-1"><span className="font-semibold">{x.name}</span> <span className="text-soft">{x.reason} ({x.by}, <Time at={x.at} as="date" />)</span></div>
                      {manage && <Button small busy={withdraw.busy} onClick={() => void withdraw.run({ container: x.container })}>{t('guard.withdraw')}</Button>}</div>
                  )} />
                ) : <p className="text-soft">{t('guard.noExceptions')}</p>}
              </Section>
              <Section title={t('guard.rules')} description={t('guard.rulesBody')}>
                {manage ? <Rules key={JSON.stringify(d.policy)} now={d.policy} loose={d.rows.filter((r) => r.loose).map((r) => r.rule)} saved={() => state.retry()} /> : <p>{t(`guard.others.${d.policy.others}`)}, {t(`guard.admins.${d.policy.admins}`)}</p>}
                <div className="mt-4"><Notice title={t('guard.limit')}>{t('guard.limitBody')}</Notice></div>
                <div className="mt-4"><Disclosure title={t('guard.table')}>
                  <div className="h-96"><Table label={t('guard.table')} rows={d.rows} rowKey={(r) => r.rule} fileName="guard" columns={[
                    { id: 'rule', header: t('guard.setting'), value: (r) => t(`rule.${r.rule as 'privileged'}.title`) },
                    { id: 'others', header: t('guard.forOthers'), value: (r) => t(`verdict.${r.others}`), width: 160 }, { id: 'admins', header: t('guard.forAdmins'), value: (r) => t(`verdict.${r.admins}`), width: 180 },
                  ]} /></div>
                </Disclosure></div>
              </Section>
            </div>
          );
        }}
      </View>
    </Page>
  );
}

function Rules({ now, loose, saved }: { now: Policy; loose: string[]; saved: () => void }) {
  const t = useT('ctr');
  const [p, setP] = useState(now);
  const [list, setList] = useState(now.registries.join('\n'));
  const put = (x: Partial<Policy>) => setP((o) => ({ ...o, ...x }));
  const set = useAction<{ policy: Policy }>('containers.guard.set', { faults: 'inline', done: () => t('guard.saved'), onDone: saved, ask: () => ({ title: t('guard.askTitle'), body: t('guard.askBody'), verb: t('guard.save'), keep: t('guard.leave') }) });
  const same = JSON.stringify(now) === JSON.stringify(strict);
  return (
    <Form submit={t('guard.save')} busy={set.busy} fault={set.fault} cancel={t('guard.reset')} onCancel={same ? undefined : () => void set.run({ policy: strict })}
      onSubmit={() => void set.run({ policy: { ...p, own: p.others === 'own' ? p.own : [], registries: list.split(/[\s,]+/).filter(Boolean) } })}>
      <Choice label={t('guard.forOthers')} value={p.others} onChange={(others) => put({ others })} options={(['strict', 'normal', 'own'] as const).map((v) => ({ value: v, label: t(`guard.others.${v}`), hint: t(`guard.othersHint.${v}`) }))} />
      {p.others === 'own' && <div className="pl-6">{loose.map((r) => <Checkbox key={r} checked={p.own.includes(r)} onChange={(on) => put({ own: on ? [...p.own, r] : p.own.filter((x) => x !== r) })} label={t('guard.loosen', { rule: t(`rule.${r as 'ports'}.title`) })} />)}</div>}
      <Choice label={t('guard.forAdmins')} value={p.admins} onChange={(admins) => put({ admins })} options={(['ask', 'allow'] as const).map((v) => ({ value: v, label: t(`guard.admins.${v}`), hint: t(`guard.adminsHint.${v}`) }))} />
      <Field label={t('guard.registries')} hint={t('guard.registriesHint')}><TextArea value={list} onChange={setList} rows={3} mono /></Field>
      <Checkbox checked={p.fixed} onChange={(fixed) => put({ fixed })} label={t('guard.fixed')} hint={t('guard.fixedHint')} />
    </Form>
  );
}
