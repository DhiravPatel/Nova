import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can } from '@/sdk';
import { Button, Notice, Page, Section, State, Toolbar } from '@/ui';
import { EnterWords, KeySteps } from './Keys.tsx';
import { PlanForm } from './PlanForm.tsx';
import { TargetForm } from './Target.tsx';
import type { Overview, Target } from './types.ts';

/** Three steps to the first plan. What is done already is skipped, so everybody can go on later. */
export function Start({ o, onDone }: { o: Overview; onDone: () => void }) {
  const t = useT('bkp');
  const [entering, setEntering] = useState(false);
  const [found, setFound] = useState<{ target: Target; count: number }>();
  const done = { target: o.targets.length > 0, key: !!o.key?.confirmedAt, plan: false };
  const now = !done.target ? 'target' : !done.key ? 'key' : 'plan';
  const may = can(now === 'plan' ? 'backups.manage' : 'backups.targets');
  return (
    <Page padded toolbar={o.plans.length > 0 && <Toolbar label={t('start.title')}><Button icon={ArrowLeft} onClick={onDone}>{t('back.all')}</Button></Toolbar>}>
      <div className="mx-auto max-w-2xl">
        {o.plans.length === 0 && <div className="mb-6"><h1 className="text-title font-semibold">{t('none.title')}</h1><p className="text-soft">{t('start.body')}</p></div>}
        <ol aria-label={t('start.steps')} className="mb-6 flex flex-wrap gap-x-6 gap-y-1">
          {(['target', 'key', 'plan'] as const).map((x) => <li key={x} aria-current={x === now ? 'step' : undefined} className={x === now ? 'font-semibold' : undefined}><State tone={done[x] ? 'success' : x === now ? 'info' : 'off'}>{t(`start.${x}`)}</State></li>)}
        </ol>
        {found && <div className="mb-4"><Notice title={t('key.found', { count: found.count })} action={{ label: t('key.enter'), run: () => setEntering(true) }}>{t('key.foundBody')}</Notice></div>}
        {!may ? <Notice title={t('start.others')}>{t(`start.other.${now}`)}</Notice> : now === 'target' ? (
          <Section title={t('target.first')} description={t('target.firstBody')}><TargetForm onDone={(target, count) => setFound(count > 0 ? { target, count } : undefined)} /></Section>
        ) : now === 'key' ? (
          <Section title={t('key.title')} description={t('key.body')}>
            <KeySteps known={o.key} />
            {!found && !o.key && <p className="mt-4"><Button variant="quiet" onClick={() => setEntering(true)}>{t('key.enterInstead')}</Button></p>}
          </Section>
        ) : <Section title={t('plan.new')} description={t('plan.newBody')}><PlanForm o={o} onDone={onDone} onCancel={o.plans.length ? onDone : undefined} /></Section>}
      </div>
      {entering && <EnterWords targets={o.targets} at={found?.target} onDone={() => setFound(undefined)} onClose={() => setEntering(false)} />}
    </Page>
  );
}
