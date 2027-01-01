import { Star, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Dialog, Field, Notice, Section, Segmented, Select, TextArea, View } from '@/ui';
import { DatabaseSteps } from './DatabaseSteps.tsx';
import { CommitList } from './Release.tsx';
import type { App, BackPlan, Run } from './types.ts';
import { EnvMark, firstEnv, nameOf, reads, ReleaseFault, titleOf, useParams, useSure } from './work.tsx';

interface BackIn { app: string; name: string; env: string; release?: string; settings: 'then' | 'today'; group?: boolean }

/** Two taps on a phone: "Go back", then the button here. Everything is chosen already, and the server's question is this dialog. */
export function BackDialog({ app, env: asked, release: first, onClose }: { app: App; env?: string; release?: string; onClose: () => void }) {
  const t = useT('dep');
  const { go } = useParams();
  const live = app.envs.filter((e) => e.live);
  const [envName, setEnv] = useState((live.find((e) => e.name === asked) ?? live.find((e) => e.values === 'production') ?? live[0] ?? firstEnv(app, asked))?.name ?? '');
  const env = app.envs.find((e) => e.name === envName);
  const [release, setRelease] = useState(first);
  const [wanted, setSettings] = useState<'then' | 'today'>();
  const [group, setGroup] = useState(false);
  const state = useWish<BackPlan>('releases.back.plan', { app: app.id, env: envName, ...(release && { release }) }, { keep: true, enabled: !!env });
  const d = state.data;
  const target = d?.release;
  const gone = d?.settings.filter((s) => s.change === 'gone') ?? [];
  const settings = wanted ?? (gone.length ? 'today' : 'then');
  const back = useSure<BackIn, { run: string | Run }>('releases.back', app.name, (o) => go({ run: typeof o.run === 'string' ? o.run : o.run.id }));
  const send = (how = settings) => env && target && void back.go({ app: app.id, name: app.name, env: env.name, release: target.id, settings: how, ...(group && { group: true }) });
  const nearest = d?.nearest;
  return (
    <Dialog open onClose={onClose} title={t('back.title', { app: display(app.name) })} description={env && <span className="flex flex-wrap items-center gap-2"><EnvMark env={env} />{env.live && t('back.stops', { release: nameOf(env.live) })}</span>} footer={
      <>
        <Button onClick={onClose}>{t('back.keep')}</Button>
        <Button variant="primary" icon={Undo2} busy={back.busy} disabledReason={target ? undefined : t(d ? 'back.none' : 'back.looking')} onClick={() => send()}>{target ? t('back.verb', { release: nameOf(target) }) : t('back.open')}</Button>
      </>
    }>
      <div className="flex flex-col gap-4">
        {back.fault && (
          <ReleaseFault fault={back.fault} app={app} env={envName}
            act={back.fault.code === 'DEP-10-E2' ? { label: t('back.withToday'), run: () => { setSettings('today'); send('today'); } } : back.fault.code === 'DEP-10-E1' && nearest ? { label: t('back.nearest', { release: nameOf(nearest) }), run: () => { setRelease(nearest.id); back.clear(); } } : undefined} />
        )}
        {live.length > 1 && <Field label={t('release.where')} required><Segmented label={t('release.where')} value={envName} onChange={(v) => { setEnv(v); setRelease(undefined); setSettings(undefined); }} options={live.map((e) => ({ value: e.name, label: display(e.label) }))} /></Field>}
        <View state={state} skeleton="text">
          {(x) => (
            <div className="flex flex-col gap-4">
              {!x.release && (
                <Notice tone="warning" title={t(x.back.length || release ? 'back.cleaned' : 'back.nothing')} action={x.nearest ? { label: t('back.nearest', { release: nameOf(x.nearest) }), run: () => setRelease(x.nearest!.id) } : undefined}>{t(x.back.length || release ? 'back.cleanedBody' : 'back.nothingBody')}</Notice>
              )}
              {x.back.length > 0 && (
                <Field label={t('back.to')} required>
                  <Select value={x.release?.id ?? ''} onChange={(v) => { setRelease(v); setSettings(undefined); }} options={x.back.map((r) => ({ value: r.id, label: titleOf(r), icon: r.star ? Star : undefined, hint: t(r.star ? 'back.starred' : r.worked ? 'back.worked' : 'back.untested', { time: format.ago(r.createdAt) }) }))} />
                </Field>
              )}
              {x.release && (
                <>
                  <section>
                    <h3 className="mb-1 font-semibold">{t('back.undone', { count: x.lost.length })}</h3>
                    {x.lost.length > 0 && <CommitList list={x.lost} label={t('back.lost')} />}
                  </section>
                  {x.database.length > 0 && <section><h3 className="mb-1 font-semibold">{t('back.database', { count: x.database.length })}</h3><p className="mb-2">{t('back.databaseBody')}</p><DatabaseSteps list={x.database} label={t('database.steps')} /></section>}
                  {x.settings.length > 0 && (
                    <section>
                      <h3 className="mb-1 font-semibold">{t('back.settings')}</h3>
                      <ul className="mb-2">{x.settings.map((s) => <li key={s.name} className="[overflow-wrap:anywhere]"><span className="font-mono text-small">{display(s.name)}</span>: <span className={s.change === 'gone' ? 'text-danger' : ''}>{t(`setting.${s.change}`)}</span></li>)}</ul>
                      {gone.length > 0 && <Notice tone="warning" title={t('back.secretGone')}>{t('back.secretGoneBody')}</Notice>}
                      <Segmented label={t('back.settings')} value={settings} onChange={setSettings} options={[{ value: 'then', label: t('back.then') }, { value: 'today', label: t('back.today') }]} />
                    </section>
                  )}
                  {app.group && <Checkbox label={t('back.group', { group: display(app.group) })} checked={group} onChange={setGroup} />}
                  <p className="text-soft">{t('back.freeze')}</p>
                </>
              )}
            </div>
          )}
        </View>
      </div>
    </Dialog>
  );
}

/** Asked afterwards, because nobody fills in a form while something is broken. */
export function AskReason({ run }: { run: Run }) {
  const t = useT('dep');
  const [text, setText] = useState('');
  const save = useAction<{ run: string; reason: string }>('releases.reason', { invalidate: reads, done: () => t('reason.done') });
  if (!run.asksReason || run.reason) return null;
  return (
    <Section title={t('reason.title')} description={t('reason.body')}>
      <div className="flex max-w-xl flex-col gap-2">
        <Field label={t('reason.label')}><TextArea rows={2} value={text} onChange={setText} /></Field>
        <div><Button busy={save.busy} disabledReason={text.trim() ? undefined : t('reason.first')} onClick={() => save.run({ run: run.id, reason: text.trim() })}>{t('reason.save')}</Button></div>
      </div>
    </Section>
  );
}
