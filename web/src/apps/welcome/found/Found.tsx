import { useState } from 'react';
import { RefreshCw, Server } from 'lucide-react';
import { useT } from '@/i18n';
import { can, canOpenObject, openObject, useAction, useStream, useWindow } from '@/sdk';
import { Badge, Button, Checkbox, Disclosure, Empty, Field, Form, LinkButton, Notice, Page, Progress, SearchInput, Section, State, streamState, TextArea, Toolbar, View as States } from '@/ui';
import { kinds, places, type Choices, type Item, type Kind, type Place, type Sign, type View } from './types.ts';

const first: Choices = { where: ['home', 'web'], kinds: [...kinds] };

/** What already runs on the server (INS-13). Adopting only writes references. */
export default function Found() {
  const t = useT('ins');
  const { params, setParams } = useWindow();
  const [choices, setChoices] = useState(first);
  const [data, setData] = useState<View>();
  const live = useStream<View>('ins.found.watch', choices, setData);
  const again = useAction<Record<string, never>>('ins.found.again');
  const text = String(params.search ?? '');
  return (
    <Page toolbar={
      <Toolbar label={t('tabs.found')}>
        <SearchInput label={t('foundHere.filter')} value={text} onChange={(v) => setParams({ search: v || undefined }, { replace: true })} />
        <Toolbar.Space />
        <Button icon={RefreshCw} busy={again.busy} onClick={() => again.run({})}>{t('foundHere.again')}</Button>
      </Toolbar>}>
      <div className="flex h-full min-h-0 flex-col">
        <div className="shrink-0 px-(--pad) pt-2">
          <Disclosure title={t('foundHere.choices')}><Choose now={choices} onChoose={(c) => { setData(undefined); setChoices(c); }} /></Disclosure>
        </div>
        <div className="min-h-0 flex-1">
          <States state={streamState(live, data)} skeleton="cards">{(v) => <List v={v} text={text} clear={() => setParams({ search: undefined }, { replace: true })} />}</States>
        </div>
      </div>
    </Page>
  );
}

function Choose({ now, onChoose }: { now: Choices; onChoose: (c: Choices) => void }) {
  const t = useT('ins');
  const [where, setWhere] = useState<Place[]>(now.where);
  const [what, setWhat] = useState<Kind[]>(now.kinds);
  const [folders, setFolders] = useState((now.folders ?? []).join('\n'));
  const list = folders.split('\n').map((x) => x.trim()).filter(Boolean);
  const put = <V,>(l: V[], all: readonly V[], v: V, on: boolean) => all.filter((x) => (x === v ? on : l.includes(x)));
  const chosen = where.includes('folders');
  return (
    <Form submit={t('foundHere.search')} onSubmit={() => onChoose({ where, kinds: what, ...(chosen && { folders: list }) })}>
      <fieldset className="flex flex-col gap-1">
        <legend className="mb-1 font-semibold">{t('foundHere.where')}</legend>
        {places.map((p) => <Checkbox key={p} checked={where.includes(p)} onChange={(on) => setWhere(put(where, places, p, on))} label={t(`foundHere.place.${p}`)} />)}
      </fieldset>
      {where.length === 0 && <Notice tone="warning">{t('foundHere.whereNone')}</Notice>}
      {chosen && (
        <Field label={t('foundHere.folders')} hint={t('foundHere.foldersHint')} required check={() => (list.every((x) => x.startsWith('/')) ? null : t('foundHere.foldersWrong'))}>
          <TextArea mono rows={3} value={folders} onChange={setFolders} />
        </Field>
      )}
      <fieldset className="flex flex-col gap-1">
        <legend className="mb-1 font-semibold">{t('foundHere.what')}</legend>
        {kinds.map((k) => <Checkbox key={k} checked={what.includes(k)} onChange={(on) => setWhat(put(what, kinds, k, on))} label={t(`foundHere.kind.${k}`)} />)}
      </fieldset>
      {what.length === 0 && <Notice tone="warning">{t('foundHere.whatNone')}</Notice>}
    </Form>
  );
}

function List({ v, text, clear }: { v: View; text: string; clear: () => void }) {
  const t = useT('ins');
  const [hidden, setHidden] = useState(false);
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  const ignored = v.items.filter((x) => x.ignored).length;
  const wanted = v.items.filter((x) => hidden || !x.ignored);
  const shown = wanted.filter((x) => { const s = `${x.name} ${x.place} ${x.about ?? ''} ${x.project?.name ?? ''} ${x.ports.join(' ')}`.toLowerCase(); return words.every((w) => s.includes(w)); });
  return (
    <div className="flex flex-col gap-4 p-(--pad)">
      <p className="text-soft">{t('foundHere.body')}</p>
      {!v.done && <Progress label={t('foundHere.looking')} step={t('foundHere.folderCount', { count: v.folders })} />}
      {v.late && <Notice title={v.late.message}>{v.late.next}</Notice>}
      {v.done && v.partial && <Notice tone="warning">{t('foundHere.partial', { count: v.folders })}</Notice>}
      {v.unclear && (
        <Notice tone="warning" title={v.unclear.message}>
          <ul>{v.unread.map((u) => {
            const ref = { kind: 'file', id: u.file, name: u.file };
            return <li key={`${u.file}:${u.line}`} className="flex flex-wrap items-baseline gap-x-3"><span className="font-mono">{u.line ? t('foundHere.line', { file: u.file, line: String(u.line) }) : u.file}</span>{canOpenObject(ref) && <LinkButton onClick={() => void openObject(ref)}>{t('foundHere.edit')}</LinkButton>}</li>;
          })}</ul>
        </Notice>
      )}
      {v.double && (
        <Notice tone="warning" title={v.double.message}>
          <ul className="flex flex-col gap-2">{v.clashes.map((c) => (
            <li key={c.port}>{t('foundHere.port', { port: String(c.port) })}
              <ul className="ps-4">{c.claims.map((x) => <li key={`${x.kind} ${x.name}`} className="flex flex-wrap items-center gap-x-3">{t(`foundHere.claim.${x.kind}`, { name: x.name })} <State tone={x.running ? 'success' : 'off'}>{t(x.running ? 'foundHere.running' : 'foundHere.stopped')}</State></li>)}</ul>
            </li>
          ))}</ul>
        </Notice>
      )}
      {v.missing.map((m) => <Notice key={m.kind} tone="warning" title={t('foundHere.missing', { kind: m.kind })}>{m.why.message}</Notice>)}
      {ignored > 0 && <Checkbox checked={hidden} onChange={setHidden} label={t('foundHere.ignored', { count: ignored })} />}
      {shown.length === 0 && (wanted.length > 0
        ? <Empty title={t('foundHere.noMatch')} action={{ label: t('foundHere.clear'), run: clear }} />
        : v.done && (ignored > 0 ? <Empty title={t('foundHere.allIgnored')} /> : <Empty icon={Server} title={t('foundHere.empty')} />))}
      {kinds.map((k) => {
        const l = shown.filter((x) => x.kind === k);
        return l.length > 0 && (
          <Section key={k} title={t('foundHere.group', { kind: k, count: l.length })}>
            <ul className="flex flex-col divide-y divide-line">{l.map((x) => <Row key={x.key} x={x} all={v.items} />)}</ul>
          </Section>
        );
      })}
    </div>
  );
}

const tones = { sure: 'success', likely: 'info', unsure: 'warning' } as const;

function Row({ x, all }: { x: Item; all: Item[] }) {
  const t = useT('ins');
  const along = all.filter((y) => x.with.includes(y.key) && !y.adopted && !y.ignored);
  const adopt = useAction<{ key: string; with: string[] }>('ins.found.adopt', {
    done: () => t('foundHere.adopted', { name: x.name }),
    undo: () => ({ action: 'ins.found.release', input: { key: x.key } }),
  });
  const release = useAction<{ key: string }>('ins.found.release', { done: () => t('foundHere.released', { name: x.name }) });
  const ignore = useAction<{ key: string; on: boolean }>('ins.found.ignore');
  const project = x.project && { kind: 'project', id: x.project.id, name: x.project.name };
  // A project that is in NOVA already needs no adoption.
  const here = x.adopted || (x.kind === 'projects' && !!x.project);
  return (
    <li aria-label={x.name} className="flex flex-col gap-1 py-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h3 className="min-w-0 font-semibold [overflow-wrap:anywhere]">{x.name}</h3>
        {here ? <Badge tone="success">{t('foundHere.here')}</Badge> : (x.kind === 'projects' || x.certainty === 'unsure') && <Badge tone={tones[x.certainty]}>{t(`foundHere.certainty.${x.certainty}`)}</Badge>}
        {x.ignored && <Badge>{t('foundHere.ignoredMark')}</Badge>}
        {x.running && x.kind !== 'schedules' && <State tone="success">{t('foundHere.running')}</State>}
      </div>
      <p className="font-mono text-small text-soft [overflow-wrap:anywhere]">{x.place}</p>
      {x.about && <p className="text-soft [overflow-wrap:anywhere]">{x.about}</p>}
      {x.account && <p className="text-small text-soft">{t('foundHere.account', { name: x.account })}</p>}
      {x.ports.length > 0 && <p className="text-small text-soft">{t('foundHere.ports', { count: x.ports.length, list: x.ports.join(', ') })}</p>}
      {project && x.kind !== 'projects' && <p className="text-small text-soft">{t('foundHere.in', { name: project.name })}</p>}
      {(x.evidence.length > 0 || along.length > 0) && (
        <Disclosure title={t('foundHere.why')}>
          <ul className="list-disc ps-4">{x.evidence.map((s, i) => <li key={i} className="[overflow-wrap:anywhere]"><Why s={s} /></li>)}</ul>
          {along.length > 0 && !here && <p className="mt-2">{t('foundHere.along', { count: along.length, list: along.map((y) => y.name).join(', ') })}</p>}
        </Disclosure>
      )}
      <div className="mt-1 flex flex-wrap gap-2">
        {!here && (x.kind !== 'projects' || can('projects.create')) && <Button small variant="primary" busy={adopt.busy} onClick={() => adopt.run({ key: x.key, with: along.map((y) => y.key) })}>{t('foundHere.adopt')}{' '}<span className="sr-only">{x.name}</span></Button>}
        {!here && <Button small busy={ignore.busy} onClick={() => ignore.run({ key: x.key, on: !x.ignored })}>{t(x.ignored ? 'foundHere.unignore' : 'foundHere.ignore')}{' '}<span className="sr-only">{x.name}</span></Button>}
        {project && canOpenObject(project) && <Button small onClick={() => void openObject(project)}>{t('foundHere.open')}{' '}<span className="sr-only">{project.name}</span></Button>}
        {x.adopted && <Button small busy={release.busy} onClick={() => release.run({ key: x.key })}>{t('foundHere.release')}{' '}<span className="sr-only">{x.name}</span></Button>}
      </div>
    </li>
  );
}

const known = ['file', 'dependency', 'repository', 'site-port', 'site-folder', 'port-holder', 'port-silent', 'program-folder', 'service-folder', 'container-folder', 'database-file', 'task-folder'];

function Why({ s }: { s: Sign }) {
  const t = useT('ins');
  return <>{t(`foundHere.sign.${known.includes(s.says) ? s.says : 'other'}`, { name: s.name || '–', file: s.file || '–', port: String(s.port ?? '–') })}{s.doubt && s.says !== 'port-silent' && <> {t('foundHere.doubt')}</>}</>;
}
