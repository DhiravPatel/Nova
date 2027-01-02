import { ArrowLeft, Radio, SquareTerminal } from 'lucide-react';
import { Suspense, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useStream, useWindow, useWish } from '@/sdk';
import { shellName, standardPrefs, TerminalScreen, type ShellInfo, type TerminalChoices } from '@/shared/terminal';
import { Badge, Button, Card, Checkbox, Choice, Dialog, DialogView, Empty, Field, Form, IconButton, Notice, Page, Section, Select, State, TextInput, Time, Toolbar, View } from '@/ui';
import type { May, Member, Named, Share } from './types.ts';

const MINUTES = [15, 30, 60, 120, 240, 480, 1440];

/** Shells that are shared with others, in both directions (COL-02). */
export function Shells() {
  const t = useT('col');
  const { params, setParams } = useWindow();
  const may = can('collab.terminal') && can('terminal.use');
  const state = useWish<Share[]>('share.list', {}, { on: 'share.*', keep: true });
  const share = () => setParams({ shell: 'choose' });
  const mine = state.data?.filter((s) => s.mine) ?? [];
  const others = state.data?.filter((s) => !s.mine) ?? [];
  return (
    <Page padded toolbar={may && <Toolbar label={t('tab.shells')}><Toolbar.Space /><Button variant="primary" icon={Radio} onClick={share}>{t('shells.share')}</Button></Toolbar>}>
      <View state={state} isEmpty={(d) => !d.length} empty={{ icon: SquareTerminal, title: t('shells.none'), body: t('shells.noneBody'), ...(may && { action: { label: t('shells.share'), run: share } }) }}>
        {() => (
          <>
            {mine.length > 0 && <Section title={t('shells.mine')}><div className="flex flex-col gap-3">{mine.map((s) => <Mine key={s.id} first={s} />)}</div></Section>}
            {others.length > 0 && (
              <Section title={t('shells.others')}>
                <ul className="flex flex-col divide-y divide-line">
                  {others.map((s) => <li key={s.id} className="flex flex-wrap items-center gap-3 py-2"><span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{s.title}<span className="block text-small text-soft">{t('shells.by', { name: s.owner })} · {t(`may.${s.may as May}`)} · {t('shells.until', { time: format.time(s.until) })}</span></span><Button small onClick={() => setParams({ share: s.id })}>{t('shells.open')}</Button></li>)}
                </ul>
              </Section>
            )}
          </>
        )}
      </View>
      {typeof params.shell === 'string' && may && <ShareDialog shell={params.shell === 'choose' ? '' : params.shell} onClose={() => setParams({ shell: undefined }, { replace: true })} />}
    </Page>
  );
}

const marks = ['bg-info', 'bg-success', 'bg-warning', 'bg-danger', 'bg-accent', 'bg-ink'];
/** The people of a shared shell. The colour only helps; the word says who types. */
function People({ s, children }: { s: Share; children?: (p: Member) => React.ReactNode }) {
  const t = useT('col');
  return (
    <ul aria-label={t('shells.people')} className="flex flex-col gap-1">
      {s.people.map((p) => (
        <li key={p.person} className="flex flex-wrap items-center gap-2">
          <span aria-hidden className={`size-2.5 rounded-full ${marks[p.colour % marks.length]}`} />
          <span className="min-w-0 [overflow-wrap:anywhere]">{p.name}</span>
          <span className="text-small text-soft">{t(`may.${p.may}`)}</span>
          {p.typing ? <State tone="busy">{t('shells.typing')}</State> : <State tone={p.here ? 'success' : 'off'}>{t(p.here ? 'shells.here' : 'shells.away')}</State>}
          <span className="flex-1" />{p.may !== 'own' && children?.(p)}
        </li>
      ))}
    </ul>
  );
}

function Mine({ first }: { first: Share }) {
  const t = useT('col');
  const [s, setS] = useState(first);
  useStream<Share>('share.watch', { id: first.id }, setS);
  const [add, setAdd] = useState(false);
  const ask = { title: t('share.ask'), body: t('share.means'), verb: t('share.allow'), keep: t('share.keep'), danger: true };
  const allow = useAction<{ id: string; people: { person: string; may: May }[] }>('share.allow', { ask: () => ask, onDone: () => setAdd(false) });
  const remove = useAction<{ id: string; person: string }>('share.remove');
  const end = useAction<{ id: string }>('share.end', { done: () => t('shells.ended'), invalidate: 'share.list' });
  return (
    <Card title={s.title} icon={Radio} actions={<Button small variant="danger" busy={end.busy} onClick={() => end.run({ id: s.id })}>{t('shells.end')}</Button>}>
      <p className="text-soft">{t('shells.until', { time: format.time(s.until) })}</p>
      {s.raised && <p><State tone="warning">{t('share.raised')}</State></p>}
      <People s={s}>{(p) => (
        <>
          {!s.raised && <Button small onClick={() => allow.run({ id: s.id, people: [{ person: p.person, may: p.may === 'type' ? 'watch' : 'type' }] })}>{t(p.may === 'type' ? 'shells.onlyWatch' : 'shells.letType')}</Button>}
          <Button small onClick={() => remove.run({ id: s.id, person: p.person })} aria-label={t('shells.removeName', { name: p.name })}>{t('shells.remove')}</Button>
        </>
      )}</People>
      <div><Button small onClick={() => setAdd(true)}>{t('shells.add')}</Button></div>
      {add && (
        <Dialog open sticky onClose={() => setAdd(false)} title={t('shells.add')}>
          <Adding raised={s.raised} without={s.people.map((p) => p.person)} busy={allow.busy} onAdd={(people) => allow.run({ id: s.id, people })} onClose={() => setAdd(false)} />
        </Dialog>
      )}
    </Card>
  );
}

function Adding({ raised, without, busy, onAdd, onClose }: { raised: boolean; without: string[]; busy: boolean; onAdd: (p: { person: string; may: May }[]) => void; onClose: () => void }) {
  const t = useT('col');
  const [who, setWho] = useState<string[]>([]);
  const [may, setMay] = useState<May>('watch');
  return <Form submit={t('share.allow')} busy={busy} onCancel={onClose} disabledReason={who.length ? undefined : t('share.nobody')} onSubmit={() => onAdd(who.map((person) => ({ person, may })))}><Choose who={who} setWho={setWho} without={without} /><Rights raised={raised} may={may} setMay={setMay} /></Form>;
}

function Choose({ who, setWho, without = [] }: { who: string[]; setWho: (fn: (l: string[]) => string[]) => void; without?: string[] }) {
  const t = useT('col');
  const people = useWish<Named[]>('share.people', {});
  const list = (people.data ?? []).filter((p) => !without.includes(p.person));
  return (
    <fieldset>
      <legend className="mb-1 font-semibold">{t('share.who')}</legend>
      <DialogView state={people} skeleton="text">{() => (list.length ? <div className="flex max-h-48 flex-col gap-1 overflow-y-auto">{list.map((p) => <Checkbox key={p.person} checked={who.includes(p.person)} onChange={(v) => setWho((l) => (v ? [...l, p.person] : l.filter((x) => x !== p.person)))} label={p.name} />)}</div> : <p className="text-soft">{t('share.noPeople')}</p>)}</DialogView>
    </fieldset>
  );
}

function Rights({ raised, may, setMay }: { raised: boolean; may: May; setMay: (m: May) => void }) {
  const t = useT('col');
  return <>
    <h3 className="-mb-2 font-semibold">{t('share.may')}</h3>
    <Choice label={t('share.may')} value={raised ? 'watch' : may} onChange={setMay} options={[{ value: 'watch', label: t('may.watch'), hint: t('share.watchHint') }, { value: 'type', label: t('may.type'), hint: t('share.typeHint'), ...(raised && { disabledReason: t('share.raisedOnly') }) }]} />
    {!raised && may === 'type' && <Notice tone="warning" title={t('share.means')}>{t('share.meansBody')}</Notice>}
  </>;
}

interface ShareIn { shell: string; title: string; people: { person: string; may: May }[]; minutes: number; earlier: boolean }
/** Shares one own shell. The server asks for a word and a fresh identity, because whoever types there acts as its owner. */
function ShareDialog({ shell: first, onClose }: { shell: string; onClose: () => void }) {
  const t = useT('col');
  const shells = useWish<{ shells: ShellInfo[] }>('terminal.list', {});
  const list = (shells.data?.shells ?? []).filter((s) => s.state === 'running');
  const [chosen, setChosen] = useState(first);
  const shell = list.find((s) => s.id === chosen) ?? (first ? undefined : list[0]);
  const [title, setTitle] = useState('');
  const [who, setWho] = useState<string[]>([]);
  const [may, setMay] = useState<May>('watch');
  const [minutes, setMinutes] = useState('60');
  const [earlier, setEarlier] = useState(false);
  const start = useAction<ShareIn, Share>('share.start', { faults: 'inline', invalidate: 'share.list', onDone: onClose, done: () => t('share.done'), ask: () => ({ title: t('share.ask'), body: t(may === 'type' ? 'share.means' : 'share.watchMeans'), verb: t('share.go'), keep: t('share.keep'), danger: true }) });
  const raised = !!shell?.raised || start.fault?.code === 'COL-02-E1';
  return (
    <Dialog open sticky onClose={onClose} title={t('share.title')} description={t('share.about')}>
      <DialogView state={shells} skeleton="text">
        {() => (!shell ? <Empty icon={SquareTerminal} title={t(first ? 'share.gone' : 'share.noShell')} body={t('share.noShellBody')} /> : (
          <Form submit={t('share.go')} busy={start.busy} fault={start.fault} onCancel={onClose} disabledReason={who.length ? undefined : t('share.nobody')}
            onSubmit={() => start.run({ shell: shell.id, title: title.trim() || shellName(shell), people: who.map((person) => ({ person, may: raised ? 'watch' : may })), minutes: Number(minutes), earlier })}>
            {list.length > 1 && <Field label={t('share.shell')}><Select value={shell.id} onChange={setChosen} options={list.map((s) => ({ value: s.id, label: shellName(s) }))} /></Field>}
            <Field label={t('share.name')} hint={t('share.nameHint')}><TextInput value={title} onChange={setTitle} /></Field>
            <Choose who={who} setWho={setWho} />
            {raised && <Notice tone="warning" title={t('share.raised')}>{t('share.raisedOnly')}</Notice>}
            <Rights raised={raised} may={may} setMay={setMay} />
            <Field label={t('share.minutes')} hint={t('share.minutesHint')}><Select value={minutes} onChange={setMinutes} options={MINUTES.map((m) => ({ value: String(m), label: format.duration(m * 60_000) }))} /></Field>
            <Checkbox checked={earlier} onChange={setEarlier} label={t('share.earlier')} hint={t('share.earlierHint')} />
          </Form>
        ))}
      </DialogView>
    </Dialog>
  );
}

/** A shell of somebody else. It is always said whose it is and whose hand is on the keyboard (COL-R2). */
export function Joined({ id, back }: { id: string; back: () => void }) {
  const t = useT('col');
  const { visible, active, phone } = useWindow();
  const [s, setS] = useState<Share>();
  const [over, setOver] = useState(false);
  const live = useStream<Share>('share.watch', { id }, setS);
  const choices = useWish<TerminalChoices>('terminal.choices', {}, { enabled: can('terminal.use'), keep: true });
  const ended = s?.ended || (over ? 'over' : '');
  const typing = s?.people.filter((p) => p.typing).map((p) => p.name) ?? [];
  if (live.fault && !s) return <Empty icon={Radio} title={live.fault.code === 'NOT-FOUND' ? t('joined.gone') : live.fault.message} body={t('joined.goneBody')} action={{ label: t('joined.back'), run: back }} />;
  if (!s) return <p role="status" className="p-(--pad) text-soft">{t('joined.opening')}</p>;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={s.title}>
        <IconButton icon={ArrowLeft} label={t('joined.back')} onClick={back} />
        <strong className="max-w-60 truncate">{t('joined.title', { name: s.owner, title: s.title })}</strong>
        <Badge tone={s.may === 'type' ? 'warning' : 'neutral'}>{t(`may.${s.may}`)}</Badge>
        <span role="status" className="text-small text-soft">{typing.length > 0 && t('joined.types', { names: typing.join(', ') })}</span>
        <Toolbar.Space />
        <span className="text-small text-soft">{t('joined.ends')} <Time at={s.until} as="time" /></span>
      </Toolbar>
      {ended ? <div className="p-(--pad)"><Notice title={t(t.has(`joined.ended.${ended}`) ? `joined.ended.${ended}` : 'joined.ended.over')} action={{ label: t('joined.back'), run: back }} /></div> : (
        <>
          {s.held && s.may === 'type' && <div className="shrink-0 p-2"><Notice tone="warning" title={t('joined.held', { name: s.owner })}>{t('joined.heldBody')}</Notice></div>}
          {s.may === 'type' && !s.held && <p className="shrink-0 border-b border-line px-(--pad) py-1 text-small text-soft">{t('joined.acts', { name: s.owner })}</p>}
          <div className="min-h-0 flex-1">
            <Suspense fallback={null}>
              <TerminalScreen id={id} stream="share.attach" label={t('joined.title', { name: s.owner, title: s.title })} active={active} visible={visible} prefs={choices.data?.prefs ?? standardPrefs} keyBar={phone && s.may === 'type'} fit="keep"
                onGone={() => setOver(true)} onNew={back} onClose={back} />
            </Suspense>
          </div>
        </>
      )}
      <div className="max-h-28 shrink-0 overflow-y-auto border-t border-line p-2"><People s={s} /></div>
    </div>
  );
}
