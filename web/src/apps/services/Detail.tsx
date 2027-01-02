import { ArrowLeft, Ellipsis } from 'lucide-react';
import { useEffect } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, format, openApp, openObject, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Code, Empty, IconButton, KeyValue, LinkButton, LogView, Menu, Notice, Page, Section, Tabs, Time, Toolbar, View, type MenuItem, type ViewState } from '@/ui';
import { useAct } from './Act.tsx';
import { Definition } from './Definition.tsx';
import { LastLines, StateOf, useWords } from './parts.tsx';
import { Settings } from './Settings.tsx';
import type { Details, Listing, Service } from './types.ts';

/** One service: whether it works, what it does, what hangs on it, and what it says. */
export function Detail({ unit, state, menu, vital }: { unit: string; state: ViewState<Listing>; menu: (s: Service) => MenuItem[]; vital: (s: Service) => void }) {
  const t = useT('svc');
  const words = useWords();
  const act = useAct();
  const { params, setParams, setTitle } = useWindow();
  const may = useCan('services.control');
  const edit = useCan('services.edit');
  const logs = useCan('logs.read');
  const s = state.data?.services.find((x) => x.unit === unit && x.group !== 'personal') ?? state.data?.services.find((x) => x.unit === unit);
  const more = useWish<Details>('services.get', { unit }, { enabled: !!s && s.group !== 'personal', keep: true, on: 'service.*' });
  const title = s ? words.title(s) : unit;
  useEffect(() => {
    setTitle(title);
    return () => setTitle('');
  }, [title, setTitle]);
  const own = s?.group === 'personal';
  const change = edit && !own && s?.vital !== 'core' && s?.vital !== 'nova';
  const tab = params.tab === 'log' && logs ? 'log' : params.tab === 'definition' && !own ? 'definition' : params.tab === 'settings' && change ? 'settings' : 'about';
  const back = () => setParams({ service: undefined, tab: undefined });
  const links = (l: string[]) => (l.length ? <span className="flex flex-wrap gap-x-3">{l.map((n) => <LinkButton key={n} onClick={() => setParams({ service: n, tab: undefined })}>{n.replace(/\.service$/, '')}</LinkButton>)}</span> : t('none'));
  const d = more.data;
  const locked = s?.vital === 'core' || s?.vital === 'nova';
  return (
    <Page padded={false} toolbar={
      <Toolbar label={title}>
        <IconButton icon={ArrowLeft} label={t('back')} onClick={back} />
        <span className="min-w-0 truncate font-semibold">{title}</span>
        {s && <StateOf state={s.state} />}
        <Toolbar.Space />
        {s && may && s.group !== 'personal' && !s.vital && s.can.filter((v) => v === 'start' || v === 'restart').map((v) => <Button key={v} variant="primary" onClick={() => act({ verb: v, service: s })}>{t(`verb.${v}`)}</Button>)}
        {s && edit && s.vital && !locked && s.state === 'running' && <Button onClick={() => vital(s)}>{t('verb.vital')}</Button>}
        {s && <Menu trigger={<IconButton icon={Ellipsis} label={t('more', { name: title })} />} items={() => menu(s).slice(1)} />}
      </Toolbar>}>
      <View state={state}>
        {() => !s ? <Empty title={t('gone')} body={<Code>{unit}</Code>} action={{ label: t('back'), run: back }} /> : (
          <Tabs label={title} value={tab} onChange={(v) => setParams({ tab: v === 'about' ? undefined : v })}
            tabs={[{ id: 'about', label: t('tab.about') }, ...(logs && s.group !== 'personal' ? [{ id: 'log', label: t('tab.log') }] : []), ...(own ? [] : [{ id: 'definition', label: t('tab.definition') }]), ...(change ? [{ id: 'settings', label: t('tab.settings') }] : [])]}>
            {tab === 'log' ? (
              <LogView fileName={s.name} label={t('logOf', { name: title })} stream="logs.follow" input={{ kind: 'service', name: s.unit }} empty={{ title: t('logEmpty') }} />
            ) : tab === 'definition' ? <div className="h-full overflow-auto p-(--pad)"><Definition service={s} /></div> : tab === 'settings' ? <div className="h-full overflow-auto p-(--pad)"><Settings service={s} /></div> : (
              <div className="flex h-full flex-col gap-6 overflow-auto p-(--pad)">
                {s.exit && (
                  <Notice tone={s.state === 'failed' ? 'danger' : 'warning'} title={s.exit.text} action={logs && s.group !== 'personal' ? { label: t('job.log'), run: () => setParams({ tab: 'log' }) } : undefined}>
                    <p>{s.exit.cause}</p>
                    {s.state === 'failed' && s.group !== 'personal' && <div className="mt-2 text-ink"><LastLines unit={s.unit} /></div>}
                  </Notice>
                )}
                {s.missing && <Notice tone="warning" title={t('mode.missingShort')}>{t('mode.missing')}</Notice>}
                {s.vital && <Notice tone="info" title={t('protectedTitle')}>{t(`vital.${s.vital}`)} {t(locked ? 'vital.locked' : 'vital.timer')}</Notice>}
                {words.what(s) && <p className="text-read">{words.what(s)}</p>}
                <KeyValue items={[
                  { label: t('column.state'), value: <StateOf state={s.state} /> },
                  { label: t('column.since'), value: s.since ? <Time at={s.since} as="dateTime" /> : t('unknown') },
                  { label: t('column.memory'), value: s.memory ? format.bytes(s.memory, { binary: true }) : t('none') },
                  { label: t('restarts'), value: format.number(s.restarts) },
                  { label: t('atStart'), value: t(`mode.${s.mode}`) },
                  { label: t('unit'), value: <Code>{s.unit}</Code>, copy: s.unit },
                  ...(s.project ? [{ label: t('project'), value: canOpenObject({ kind: 'project', id: s.project.id, name: s.project.name }) ? <LinkButton onClick={() => openObject({ kind: 'project', id: s.project!.id, name: s.project!.name })}>{s.project.name}</LinkButton> : s.project.name }] : []),
                  ...(d?.ports.length ? [{ label: t('ports'), value: <span className="flex flex-wrap gap-2">{d.ports.map((p) => <LinkButton key={p} onClick={() => openApp('previews', { tab: undefined, search: String(p) })}>{p}</LinkButton>)}</span> }] : []),
                  ...(d?.account ? [{ label: t('account'), value: <Code>{d.account}</Code> }] : []),
                  ...(d?.file ? [{ label: t('file'), value: <Code>{d.file}</Code>, copy: d.file }] : []),
                ]} />
                {s.triggers.length > 0 && (
                  <Section title={t('wakes.title')} description={t('wakes.body')}>
                    <div className="flex flex-wrap gap-2">{s.triggers.map((x) => <span key={x.name} className="flex items-center gap-2"><Code>{x.name}</Code><Badge tone={x.armed ? 'info' : 'neutral'}>{t(x.armed ? 'wakes.on' : 'wakes.off')}</Badge></span>)}</div>
                  </Section>
                )}
                {d && (
                  <Section title={t('relations')}>
                    <KeyValue items={[{ label: t('needs'), value: links(d.needs) }, { label: t('neededBy'), value: links(d.neededBy) }, ...(d.conflicts.length ? [{ label: t('conflicts'), value: links(d.conflicts) }] : [])]} />
                  </Section>
                )}
              </div>
            )}
          </Tabs>
        )}
      </View>
    </Page>
  );
}
