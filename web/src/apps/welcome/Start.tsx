import { CircleCheck, CircleDashed } from 'lucide-react';
import { useT } from '@/i18n';
import { can, listApps, openApp, openObject, useAction, useEvent, useMe, useWindow, useWish } from '@/sdk';
import { Button, Choice, Empty, Field, LinkButton, Notice, Page, Section, View } from '@/ui';

type Step = 'create' | 'open' | 'change' | 'see' | 'next';
type Start = 'sample' | 'repository' | 'look';
export interface Welcome { choice: '' | Start; done: Step[]; project: string; hidden: boolean; team: boolean; adopt?: boolean }

export default function Begin() {
  const welcome = useWish<Welcome>('ins.welcome.get', {});
  return <Page padded><View state={welcome} skeleton="text">{(w) => <Steps w={w} put={(n) => welcome.set(() => n)} />}</View></Page>;
}

function Steps({ w, put }: { w: Welcome; put: (n: Welcome) => void }) {
  const t = useT('ins');
  const { setParams } = useWindow();
  const me = useMe();
  const save = useAction<Partial<Welcome>, Welcome>('ins.welcome.set', { onDone: put });
  // The real applications do the work. This page only watches what happens.
  useEvent('project.created', (e) => {
    if (w.choice && !w.done.includes('create')) void save.run({ project: e.object.id, done: [...w.done, 'create'] });
  });
  if (w.hidden) {
    return <Empty title={t('start.hidden')} body={t('start.hiddenBody')} action={{ label: t('start.back'), run: () => save.run({ hidden: false, choice: '' }) }} />;
  }
  const title = w.team ? t('start.teamTitle', { server: me.server.name }) : t('start.title');
  if (!w.choice && !w.team) {
    return (
      <Section title={title} description={t('start.body', { server: me.server.name })}>
        {w.adopt && <div className="mb-4"><Notice title={t('foundHere.card')} action={{ label: t('foundHere.cardGo'), run: () => setParams({ tab: 'found' }) }}>{t('foundHere.cardBody')}</Notice></div>}
        <Field label={t('start.choice')} required>
          <Choice<Start> label={t('start.choice')} value={'' as Start} onChange={(choice) => save.run({ choice, hidden: choice === 'look' })}
            options={(['sample', 'repository', 'look'] as const).map((v) => ({ value: v, label: t(`start.${v}`), hint: t(`start.${v}Hint`) }))} />
        </Field>
      </Section>
    );
  }
  const steps: Step[] = w.team ? ['open', 'see', 'next'] : ['create', 'open', 'change', 'see', 'next'];
  const has = (id: string) => listApps().some((a) => a.id === id);
  const project = { kind: 'project', id: w.project, name: '' };
  const imported = w.choice === 'repository';
  const go: Record<Step, { app: string; label: string; run: () => unknown } | null> = {
    create: imported
      ? { app: 'projects', label: t('steps.import.go'), run: () => openApp('projects', { import: true }) }
      : { app: 'projects', label: t('steps.create.go'), run: () => openApp('projects', { create: true, template: 'static' }) },
    open: { app: 'projects', label: t(w.project ? 'steps.open.go' : 'steps.open.goTeam'), run: () => (w.project && openObject(project)) || openApp('projects') },
    change: { app: 'files', label: t('steps.change.go'), run: () => openApp('files', w.project ? { project: w.project } : {}) },
    see: { app: 'previews', label: t('steps.see.go'), run: () => openApp('previews', w.project ? { project: w.project } : {}) },
    next: null,
  };
  const tick = (s: Step, on: boolean) => save.run({ done: on ? [...w.done, s] : w.done.filter((x) => x !== s) });
  const done = steps.filter((s) => w.done.includes(s)).length;
  const now = steps.find((s) => !w.done.includes(s));
  const next = [
    { id: 'repository', app: 'projects', run: () => openApp('projects', { import: true }) },
    { id: 'backup', app: 'backups', run: () => openApp('backups', { create: true }) },
    ...(can('people.manage') ? [{ id: 'colleague', app: 'people', run: () => openApp('people', { tab: 'people', invite: true }) }] : []),
    ...(w.project && !imported ? [{ id: 'delete', app: 'projects', run: () => openObject(project) || openApp('projects') }] : []),
  ].filter((x) => has(x.app));
  return (
    <Section title={title} description={w.team ? t('start.teamBody') : t('start.body', { server: me.server.name })}>
      <p className="mb-2 text-soft" role="status">{t('start.progress', { done, total: steps.length })}</p>
      {me.server.lowMemory && w.choice === 'sample' && <div className="mb-3"><Notice>{t('start.low')}</Notice></div>}
      <ol className="flex flex-col gap-2">
        {steps.map((s) => {
          const ready = w.done.includes(s);
          const text = s === 'create' && imported ? 'import' : s;
          const g = go[s];
          return (
            <li key={s} aria-current={s === now ? 'step' : undefined} className={`flex gap-3 rounded-md border p-3 ${s === now ? 'border-accent bg-tint' : 'border-line'}`}>
              {ready ? <CircleCheck size={20} aria-hidden className="mt-0.5 shrink-0 text-success" /> : <CircleDashed size={20} aria-hidden className="mt-0.5 shrink-0 text-soft" />}
              <div className="min-w-0 flex-1">
                <h3 className="font-semibold">{t(`steps.${text}.title`)}<span className="sr-only"> – {t(ready ? 'start.doneMark' : 'start.openMark')}</span></h3>
                <p className="text-soft">{t(`steps.${text}.body`)}</p>
                {s === now && (
                  <div className="mt-2 flex flex-wrap items-center gap-2">
                    {g && has(g.app) && <Button variant="primary" onClick={() => { g.run(); if (s !== 'create') void tick(s, true); }}>{g.label}</Button>}
                    {g && !has(g.app) && <p className="w-full text-small text-soft">{t('start.missing')}</p>}
                    {s === 'next' && next.map((n) => <Button key={n.id} onClick={() => { n.run(); void tick(s, true); }}>{t(`next.${n.id}`)}</Button>)}
                    <Button variant="quiet" busy={save.busy} onClick={() => tick(s, true)}>{t('start.skip')}</Button>
                  </div>
                )}
                {ready && <LinkButton className="text-small" onClick={() => void tick(s, false)}>{t('start.undo')}</LinkButton>}
              </div>
            </li>
          );
        })}
      </ol>
      {!now && <div className="mt-3"><Notice tone="success">{t('start.finished')}</Notice></div>}
      <div className="mt-4 flex flex-wrap gap-4">
        {!w.team && <LinkButton onClick={() => void save.run({ choice: '' })}>{t('start.again')}</LinkButton>}
        <LinkButton onClick={() => void save.run({ hidden: true, choice: 'look' })}>{t('start.look')}</LinkButton>
      </div>
    </Section>
  );
}
