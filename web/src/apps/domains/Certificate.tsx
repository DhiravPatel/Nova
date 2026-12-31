import { RefreshCw, Undo2 } from 'lucide-react';
import { useT } from '@/i18n';
import { can, format, invalidate, useAction, useRun } from '@/sdk';
import { display } from '@/shared/names';
import { Button, FaultNotice, JobProgress, KeyValue, Notice, Section, Time } from '@/ui';
import type { Address } from './types.ts';
import { CertificateMark, ProblemNotice, reads, useParams } from './work.tsx';

export function CertificatePage({ a }: { a: Address }) {
  const t = useT('dom');
  const { set, go } = useParams();
  const c = a.certificate;
  const may = can('domains.manage');
  const renew = useRun<{ id: string }>('domains.certificate.renew', () => invalidate(reads));
  const back = useAction<{ id: string }>('domains.certificate.back', { invalidate: reads, done: () => t('certificate.backDone') });
  if (!c) {
    return (
      <Section title={t('part.certificate')} description={t('certificate.about')}>
        <Notice title={t('certificate.none')} action={a.state === 'waiting' ? { label: t('next.dns'), run: () => set({ part: 'dns' }) } : undefined}>{t(a.state === 'waiting' ? 'certificate.noneWaiting' : 'certificate.noneBody')}</Notice>
      </Section>
    );
  }
  const issued = !!c.end;
  return (
    <div className="max-w-3xl">
      <Section title={t('part.certificate')} description={t('certificate.about')}>
        <div className="flex flex-col gap-4">
          {c.problem && <ProblemNotice fault={c.problem}>{issued && Date.parse(c.end) > Date.now() && <p>{t('certificate.stays', { date: format.date(c.end) })}</p>}</ProblemNotice>}
          <KeyValue items={[
            { label: t('col.state'), value: <CertificateMark c={c} /> },
            { label: t('certificate.names'), value: c.names.map(display).join(', ') },
            { label: t('certificate.authority'), value: display(c.authority) || '–' },
            ...(issued ? [{ label: t('certificate.start'), value: <Time at={c.start} as="dateTime" /> }, { label: t('certificate.end'), value: <><Time at={c.end} as="dateTime" /> · <Time at={c.end} /></> }] : []),
            { label: t('certificate.next'), value: c.next ? <Time at={c.next} as="dateTime" /> : t('certificate.byItself') },
            ...(c.attempts ? [{ label: t('certificate.attempts'), value: t('certificate.tried', { count: c.attempts }) }] : []),
            { label: t('certificate.method'), value: t(t.has(`certificate.by.${c.method}`) ? `certificate.by.${c.method}` : 'certificate.by.web') },
          ]} />
          {renew.job && <JobProgress job={renew.job} />}
          {renew.fault && <FaultNotice fault={renew.fault} />}
          {may && (
            <div className="flex flex-wrap gap-2">
              <Button icon={RefreshCw} busy={renew.busy} onClick={() => renew.go({ id: a.id })}>{t('certificate.renew')}</Button>
              <Button variant="quiet" onClick={() => go({ tab: 'certificates' })}>{t('authority.open')}</Button>
            </div>
          )}
        </div>
      </Section>
      {c.former && Date.parse(c.former.end) > Date.now() && (
        <Section title={t('certificate.former')} description={t('certificate.formerBody', { date: format.date(c.former.end) })}>
          {may && <Button icon={Undo2} busy={back.busy} onClick={() => back.run({ id: a.id })}>{t('certificate.back')}</Button>}
        </Section>
      )}
    </div>
  );
}
