import { UserRoundPlus, UsersRound } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, Card, Choice, CodeBlock, Dialog, Disclosure, Field, Form, KeyValue, Notice, Page, Select, State, TextInput, Time, Toolbar, View } from '@/ui';
import type { Deed, Help, Helper, Project, Visit } from './types.ts';

const MINUTES = [15, 30, 60, 120, 240, 480, 1440];
const kinds: Help[] = ['see', 'together', 'alone'];
const tones = { invited: 'busy', here: 'success', over: 'off' } as const;

/** People from outside who help in one project for a limited time (COL-07). */
export function Guests({ projects, project }: { projects: Project[]; project: string }) {
  const t = useT('col');
  const { params, setParams } = useWindow();
  const state = useWish<Helper[]>('helper.list', {}, { on: ['guest.*', 'person.*'], keep: true });
  const invite = () => setParams({ invite: true });
  const list = (state.data ?? []).filter((h) => !project || h.project.id === project);
  return (
    <Page padded toolbar={<Toolbar label={t('tab.guests')}><Toolbar.Space /><Button variant="primary" icon={UserRoundPlus} onClick={invite}>{t('guests.invite')}</Button></Toolbar>}>
      <View state={state} isEmpty={() => !list.length} empty={{ icon: UsersRound, title: t('guests.none'), body: t('guests.noneBody'), action: { label: t('guests.invite'), run: invite } }}>
        {() => <ul aria-label={t('tab.guests')} className="flex flex-col gap-3">{list.map((h) => <li key={h.id}><Guest h={h} /></li>)}</ul>}
      </View>
      {params.invite === true && <InviteDialog projects={projects} project={project} onClose={() => setParams({ invite: undefined }, { replace: true })} />}
    </Page>
  );
}

function Guest({ h }: { h: Helper }) {
  const t = useT('col');
  const [change, setChange] = useState(false);
  const end = useAction<{ id: string; project: string }>('helper.end', { invalidate: 'helper.list', done: () => t('guests.ended', { name: h.name }) });
  return (
    <Card title={h.name} actions={<State tone={tones[h.state]}>{t(`guests.state.${h.state}`)}</State>}>
      <KeyValue items={[
        { label: t('guests.project'), value: h.project.name }, { label: t('guests.may'), value: t(`help.${h.may}`) }, { label: t('guests.host'), value: h.host },
        h.state === 'over' ? { label: t('guests.endedAt'), value: <span><Time at={h.endedAt} as="dateTime" /> · {h.endedBy ? t('guests.endedBy', { name: h.endedBy }) : t('guests.endedSelf')}</span> } : { label: t('guests.until'), value: <Time at={h.until} as="dateTime" /> },
      ]} />
      {h.state !== 'over' && (
        <div className="flex flex-wrap gap-2">
          {h.state === 'here' && <Button small onClick={() => setChange(true)}>{t('guests.change')}</Button>}
          <Button small variant="danger" busy={end.busy} onClick={() => end.run({ id: h.id, project: h.project.id })}>{t(h.state === 'here' ? 'guests.end' : 'guests.take')}</Button>
        </div>
      )}
      {h.report && h.joinedAt && <Disclosure title={t('guests.report')}><Report v={h.report} /></Disclosure>}
      {change && <ChangeDialog h={h} onClose={() => setChange(false)} />}
    </Card>
  );
}

/** The closing list: what the guest did, and which secrets should be renewed now. */
function Report({ v }: { v: Visit }) {
  const t = useT('col');
  // The sentences of the audit log say what an action was.
  const said = useT('aud');
  const blank = Object.fromEntries(['branch', 'day', 'former', 'helper', 'language', 'new', 'old', 'package', 'person', 'version', 'versions', 'weakness'].map((k) => [k, '–']));
  const says = (d: Deed) => (said.has(`do.${d.action}`) ? said(`do.${d.action}`, { ...blank, done: d.failed ? 'no' : 'yes', object: d.object || '–' }) : `${d.action} ${d.object}`);
  return (
    <div className="flex flex-col gap-3">
      {v.secrets.length > 0 ? (
        <Notice tone="warning" title={t('guests.renew')}>
          <ul className="list-disc pl-5">{v.secrets.map((s) => <li key={s.id}>{s.name} <span className="text-small">{t(s.seen ? 'guests.seen' : 'guests.reached')}</span></li>)}</ul>
        </Notice>
      ) : <p>{t('guests.noSecrets')}</p>}
      {v.did.length ? (
        <ul aria-label={t('guests.report')} className="flex flex-col divide-y divide-line">
          {v.did.map((d, i) => <li key={i} className="flex flex-wrap items-center gap-2 py-1 text-small"><span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{says(d)}</span>{d.count > 1 && <Badge>{t('activity.times', { count: d.count })}</Badge>}{d.failed && <State tone="danger">{t('guests.failed')}</State>}<Time at={d.at} as="time" /></li>)}
        </ul>
      ) : <p className="text-soft">{t('guests.nothing')}</p>}
      {v.more && <p className="text-small text-soft">{t('guests.more')}</p>}
    </div>
  );
}

const duration = (m: number) => ({ value: String(m), label: format.duration(m * 60_000) });
function MayFields({ may, setMay, minutes, setMinutes }: { may: Help; setMay: (m: Help) => void; minutes: string; setMinutes: (m: string) => void }) {
  const t = useT('col');
  return <>
    <h3 className="-mb-2 font-semibold">{t('guests.may')}</h3>
    <Choice label={t('guests.may')} value={may} onChange={setMay} options={kinds.map((k) => ({ value: k, label: t(`help.${k}`), hint: t(`help.${k}Hint`) }))} />
    <Field label={t('guests.time')}><Select value={minutes} onChange={setMinutes} options={MINUTES.map(duration)} /></Field>
  </>;
}

interface InviteIn { project: string; name: string; may: Help; minutes: number; account?: string }
function InviteDialog({ projects, project, onClose }: { projects: Project[]; project: string; onClose: () => void }) {
  const t = useT('col');
  const [where, setWhere] = useState(project);
  const [name, setName] = useState('');
  const [may, setMay] = useState<Help>('see');
  const [minutes, setMinutes] = useState('60');
  const [account, setAccount] = useState('');
  const [made, setMade] = useState<{ helper: Helper; token: string; tunnel: boolean }>();
  const go = useAction<InviteIn, { helper: Helper; token: string; tunnel: boolean }>('helper.invite', {
    faults: 'inline', invalidate: 'helper.list', onDone: setMade, ask: (i) => ({ title: t('guests.ask', { name: i.name }), body: t(`help.${i.may}Hint`), verb: t('guests.invite'), keep: t('guests.keep'), danger: true }),
  });
  if (made) {
    const local = made.tunnel || /^(localhost|127\.|\[::1\])/.test(location.hostname);
    return (
      <Dialog open sticky onClose={onClose} title={t('guests.ready', { name: made.helper.name })} description={t('guests.readyBody')} footer={<Button variant="primary" onClick={onClose}>{t('guests.close')}</Button>}>
        <div className="flex flex-col gap-4">
          <CodeBlock label={t('guests.link')} text={`${location.origin}/#/invite/${encodeURIComponent(made.token)}`} wrap />
          <p>{t('guests.once', { time: format.dateTime(made.helper.until) })}</p>
          {local && <Notice tone="warning" title={t('guests.local')}>{t('guests.localBody')}</Notice>}
        </div>
      </Dialog>
    );
  }
  return (
    <Dialog open sticky onClose={onClose} title={t('guests.invite')} description={t('guests.about')}>
      <Form submit={t('guests.invite')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ project: where, name: name.trim(), may, minutes: Number(minutes), ...(may === 'alone' && account.trim() && { account: account.trim() }) })}>
        <Field label={t('guests.project')} required check={() => (where ? null : t('guests.projectMissing'))}><Select value={where} onChange={setWhere} options={projects.map((p) => ({ value: p.id, label: p.name }))} /></Field>
        <Field label={t('guests.name')} required><TextInput value={name} onChange={setName} autoComplete="off" /></Field>
        <MayFields may={may} setMay={setMay} minutes={minutes} setMinutes={setMinutes} />
        {may === 'alone' && <Field label={t('guests.account')} hint={t('guests.accountHint')}><TextInput mono value={account} onChange={setAccount} autoComplete="off" /></Field>}
      </Form>
    </Dialog>
  );
}

function ChangeDialog({ h, onClose }: { h: Helper; onClose: () => void }) {
  const t = useT('col');
  const [may, setMay] = useState<Help>(h.may);
  const [minutes, setMinutes] = useState('60');
  const go = useAction<{ id: string; project: string; name: string; may: Help; minutes: number }>('helper.change', { faults: 'inline', invalidate: 'helper.list', onDone: onClose, done: () => t('guests.changed'), ask: () => ({ title: t('guests.askChange', { name: h.name }), body: t(`help.${may}Hint`), verb: t('guests.change'), keep: t('guests.keep'), danger: true }) });
  return (
    <Dialog open sticky onClose={onClose} title={t('guests.changeOf', { name: h.name })}>
      <Form submit={t('guests.change')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ id: h.id, project: h.project.id, name: h.name, may, minutes: Number(minutes) })}>
        <MayFields may={may} setMay={setMay} minutes={minutes} setMinutes={setMinutes} />
      </Form>
    </Dialog>
  );
}
