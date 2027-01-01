import { ArrowLeft } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Choice, Disclosure, Empty, FaultNotice, Field, Form, Notice, Page, Select, State, TextInput, Toolbar } from '@/ui';
import { DnsView } from './Dns.tsx';
import { EntranceSetup, ready } from './Entrance.tsx';
import { cleanTarget, firstTarget, TargetFields, useTargets } from './Target.tsx';
import type { Address, Checked, Overview, Target } from './types.ts';
import { FilePlace, reads, tidyName, useCalm, useParams, type Params } from './work.tsx';

type Www = 'toName' | 'toWww' | 'both' | 'none';
interface ConnectIn { name: string; www: 'none' | 'both' | 'redirect'; main?: 'name' | 'www'; target: Target; project?: string; move?: boolean }

export function ConnectPage({ o }: { o: Overview }) {
  const t = useT('dom');
  const { go, p } = useParams();
  return (
    <Page padded toolbar={<Toolbar label={t('connect.title')}><Button icon={ArrowLeft} onClick={() => go({})}>{t('back')}</Button><h1 className="font-semibold">{t('connect.title')}</h1></Toolbar>}>
      {can('domains.manage') ? <div className="mx-auto max-w-2xl">{ready(o.entrance) ? <Fields o={o} p={p} /> : <EntranceSetup o={o} />}</div> : <Empty title={t('connect.mayNot')} body={t('connect.mayNotBody')} />}
    </Page>
  );
}

function Fields({ o, p }: { o: Overview; p: Params }) {
  const t = useT('dom');
  const { go } = useParams();
  const [text, setText] = useState('');
  const [chosen, setWww] = useState<Www>();
  const [target, setTarget] = useState<Target>({ kind: 'app' });
  const [project, setProject] = useState(p.project ?? '');
  // The proposal is made once, when the targets are known.
  const targets = useTargets();
  const proposed = useRef(false);
  useEffect(() => {
    if (!targets.data || proposed.current) return;
    proposed.current = true;
    setTarget(firstTarget(targets.data, { project: p.project, service: p.service, container: p.container, port: Number(p.port) || undefined, app: p.app, env: p.env }));
  }, [targets.data, p.project, p.service, p.container, p.port, p.app, p.env]);

  const tidy = tidyName(text);
  // A name below another name rarely has a "www" of its own.
  // The server knows the endings of all countries, so its answer counts once it is there; until then the dots are counted.
  const [own, setOwn] = useState<{ name: string; www: boolean }>();
  const alone = own && own.name === tidy?.name ? own.www : (tidy?.name.split('.').length ?? 2) <= 2;
  const www: Www = chosen ?? (tidy?.www ? 'toWww' : alone ? 'toName' : 'none');
  const asked = useCalm(tidy ? `${tidy.name} ${www === 'none' ? '' : 'www'}` : '');
  const [name = '', withWww] = asked.split(' ');
  const check = useWish<Checked>('domains.check', { name, www: !!withWww, ...(project && { project }) }, { enabled: !!name });
  const known = tidy && check.data?.name === tidy.name ? check.data : undefined;
  const { name: answered, www: byItself } = known ?? {};
  useEffect(() => { if (answered !== undefined) setOwn({ name: answered, www: !!byItself }); }, [answered, byItself]);
  const start = target.kind === 'app' ? targets.data?.apps.find((x) => x.project === target.project && x.service === target.service)?.suggest : target.kind === 'release' ? targets.data?.releases.find((x) => x.app === target.app && x.env === target.env)?.suggest : undefined;
  const connect = useAction<ConnectIn, { address: Address }>('domains.connect', {
    faults: 'inline', invalidate: reads, done: (r) => t('connect.done', { name: r.address.shown }), undo: (r) => ({ action: 'domains.disconnect', input: { id: r.address.id } }), onDone: (r) => go({ address: r.address.id }, { replace: true }),
  });
  const send = (move?: boolean) => tidy && void connect.run({
    name: tidy.name, www: www === 'none' ? 'none' : www === 'both' ? 'both' : 'redirect', ...(www !== 'none' && { main: www === 'toWww' ? 'www' : 'name' }), target: cleanTarget(target), ...(project && target.kind !== 'release' && { project }), ...(move && { move: true }),
  });
  const used = known?.used ?? (connect.fault?.code === 'DOM-USED' ? (connect.fault.data as unknown as Checked['used']) : undefined);
  const shown = tidy?.shown ?? '';
  return (
    <Form submit={tidy ? t(used?.by === 'address' ? 'connect.move' : 'connect.verb', { name: shown }) : t('connect.short')} busy={connect.busy} fault={connect.fault?.code === 'DOM-USED' ? null : connect.fault} onCancel={() => go({})}
      disabledReason={used?.by === 'found' ? t('connect.usedFoundWhy') : undefined} onSubmit={() => send(used?.by === 'address')}>
      <Field label={t('connect.name')} required check={() => (text.trim() && !tidy ? t('connect.nameWrong') : null)}
        hint={<>{t('connect.nameHint')}{tidy && tidy.name !== tidy.shown && <span className="block">{t('connect.ascii')} <span className="font-mono">{tidy.name}</span></span>}</>}>
        <TextInput mono autoFocus value={text} onChange={setText} inputMode="url" autoComplete="off" maxLength={300} />
      </Field>
      {!text && start && <div className="flex flex-wrap items-center gap-2"><span className="text-soft">{t('connect.start')}</span><Button small onClick={() => setText(start)}>{display(start)}</Button></div>}
      {known && known.suggestions.length > 0 && !used && (
        <div className="flex flex-wrap items-center gap-2"><span className="text-soft">{t('connect.maybe')}</span>{known.suggestions.slice(0, 4).map((s) => <Button key={s} small onClick={() => setText(s)}>{display(s)}</Button>)}</div>
      )}
      {used && (
        <Notice tone="warning" title={t('connect.used', { name: shown })}>
          <p>{t('connect.usedTarget', { target: display(used.target) })}</p>
          {used.by === 'address' ? <p>{t('connect.usedMove')}</p> : <><p>{t('connect.usedFound')}</p>{used.file && <FilePlace file={used.file} />}<div className="mt-2"><Button small onClick={() => go({ tab: 'found' })}>{t('connect.toFound')}</Button></div></>}
        </Notice>
      )}
      {name && !known && check.loading && tidy && <State tone="busy">{t('connect.asking')}</State>}
      {name && check.fault && !check.data && tidy?.name === name && <FaultNotice fault={check.fault} retry={check.retry} />}
      {known && (
        <Disclosure key={known.dns.state} title={t(known.dns.state === 'right' ? 'connect.leadsHere' : 'connect.recordFirst')} open={known.dns.state !== 'right'}><h2 className="sr-only">{t('part.dns')}</h2><DnsView d={known.dns} />{known.dns.state !== 'right' && <p className="mt-3 text-soft">{t('connect.anyTime')}</p>}</Disclosure>
      )}
      {tidy && (
        <Field label={t('www.label')} required>
          <Choice<Www> label={t('www.label')} value={www} onChange={setWww} options={(['toName', 'toWww', 'both', 'none'] as const).map((value) => ({ value, label: t(`www.${value}`, { name: shown }), hint: t(`www.${value}Hint`, { name: shown }) }))} />
        </Field>
      )}
      <TargetFields value={target} onChange={setTarget} />
      {target.kind !== 'app' && target.kind !== 'release' && o.projects.length > 0 && (
        <Field label={t('connect.project')} hint={t('connect.projectHint')}><Select label={t('connect.project')} value={project} onChange={setProject} options={[{ value: '', label: t('connect.noProject') }, ...o.projects.map((x) => ({ value: x.id, label: display(x.name) }))]} /></Field>
      )}
    </Form>
  );
}
