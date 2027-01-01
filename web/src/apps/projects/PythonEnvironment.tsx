import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useRun } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Code, JobProgress, Notice, Section, Select, State as Mark } from '@/ui';
import type { Project, PythonEnv } from './types.ts';

/** The own folder of a Python project for its packages (RUN-04). */
export function PythonEnvironment({ p, env, retry }: { p: Project; env: PythonEnv; retry: () => void }) {
  const t = useT('prj');
  const make = useRun<{ project: string; place?: string }>('projects.environment.make', retry);
  const remove = useAction<{ project: string }, { freed: number }>('projects.environment.remove', { done: (o) => t('env.removed', { size: format.bytes(o.freed) }), onDone: retry });
  const [place, setPlace] = useState<'inside' | 'central'>(env.place);
  const may = can('projects.run') && p.trusted;
  const good = env.state === 'ok' || env.state === 'other';
  return (
    <Section title={t('env.title')} description={t('env.body')}>
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <Mark tone={env.state === 'ok' ? 'success' : env.state === 'none' ? 'neutral' : 'warning'}>{t(`env.state.${env.state}`, { version: env.version ?? '' })}</Mark>
          {env.state !== 'none' && <Code>{display(env.path)}</Code>}
        </div>
        {env.yours && <Notice title={t('env.yours', { name: display(env.name) })}>{t('env.yoursBody')}</Notice>}
        {!good && env.state !== 'none' && <Notice tone="warning" title={t(`env.why.${env.state}`)}>{t('env.again')}</Notice>}
        {make.fault && <Notice tone="danger" title={make.fault.message} onClose={make.clear}>{make.fault.next}</Notice>}
        {make.job && <JobProgress job={make.job} />}
        {may && !env.yours && (
          <div className="flex flex-wrap items-center gap-3">
            <span className="w-64 max-w-full"><Select label={t('env.place')} value={place} onChange={setPlace} options={[{ value: 'inside', label: t('env.inside') }, { value: 'central', label: t('env.central') }]} /></span>
            <Button variant={good ? 'normal' : 'primary'} busy={make.busy} onClick={() => make.go({ project: p.id, place })}>{t(env.state === 'none' ? 'env.make' : 'env.anew')}</Button>
            {env.state !== 'none' && <Button variant="quiet" busy={remove.busy} onClick={() => remove.run({ project: p.id })}>{t('env.remove')}</Button>}
          </div>
        )}
      </div>
    </Section>
  );
}
