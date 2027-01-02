import { Download } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Code, Dialog, Field, Form, LinkButton, List, Notice, Page, Section, TextInput, Time, View } from '@/ui';
import type { OldJob, OldTable, OldTables, Schedule } from './types.ts';

/** What the classic tables run (AUT-02). Looking changes nothing; one job at a time can be taken over. */
export function Tables({ schedules }: { schedules: Schedule[] }) {
  const t = useT('aut');
  const { setParams } = useWindow();
  const got = useWish<OldTables>('automation.tables', {}, { on: 'schedule.*', keep: true });
  const [asked, ask] = useState<{ table: OldTable; job: OldJob } | null>(null);
  return (
    <Page>
      <View state={got}>
        {(o) => (
          <div>
            <p className="mb-4 max-w-prose text-soft">{t('tables.body')} {o.watched ? t('tables.watched', { time: format.dateTime(o.watched) }) : t('tables.notWatched')}</p>
            {o.tables.every((x) => x.jobs.length === 0 && !x.trouble) && <Notice tone="info">{t('empty.tables')}</Notice>}
            {o.tables.filter((x) => x.jobs.length > 0 || x.trouble).map((x) => (
              <Section key={x.path} title={t(`tables.${x.kind}`)} description={x.kind === 'own' ? undefined : <Code>{x.path}</Code>}>
                {x.trouble && <Notice tone="info">{t(`tables.${x.trouble}`)}</Notice>}
                <List label={`${t(`tables.${x.kind}`)} ${x.path}`} items={x.jobs} itemKey={(j) => `${j.line} ${j.text}`} render={(j) => (
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="flex min-w-0 flex-1 basis-64 flex-col gap-1">
                      <span className="font-mono text-small [overflow-wrap:anywhere]">{j.odd ? j.text : j.command}</span>
                      {j.odd ? <span className="text-soft">{j.odd.message}</span> : <span className="text-soft">{j.words}{j.next && <>, <Time at={j.next} /></>}{x.kind !== 'own' && j.account && <> · {j.account}</>}</span>}
                      <span className="flex flex-wrap items-center gap-2 text-small text-soft">
                        {o.watched && !j.schedule && (j.ran ? <span>{t('column.ran')} <Time at={j.ran} />, {t('tables.times', { count: j.ranCount })}</span> : <span>{t('tables.never')}</span>)}
                        {j.odd && <Badge tone="warning">{t('tables.odd')}</Badge>}
                        {j.silent && <Badge tone="warning">{t('tables.silent')}</Badge>}
                        {j.left && <Badge tone="danger">{t(`tables.${j.left}`, { account: j.account ?? '' })}</Badge>}
                        {j.found && <Badge>{j.projectName ? t('tables.foundWith', { project: display(j.projectName) }) : t('tables.found')}</Badge>}
                        {j.schedule && <Badge tone="info">{t('tables.taken')}</Badge>}
                      </span>
                    </div>
                    {j.schedule && schedules.some((s) => s.id === j.schedule) && <LinkButton onClick={() => setParams({ schedule: j.schedule })}>{schedules.find((s) => s.id === j.schedule)!.name}</LinkButton>}
                    {j.adopt && <Button small icon={Download} onClick={() => ask({ table: x, job: j })}>{t('tables.adopt')}</Button>}
                  </div>
                )} />
              </Section>
            ))}
            <p className="max-w-prose text-soft">{t('tables.others')} {t('tables.onlyOwn')}</p>
          </div>
        )}
      </View>
      {asked && <Adopt key={asked.job.text} {...asked} onClose={() => ask(null)} />}
    </Page>
  );
}

function Adopt({ table, job, onClose }: { table: OldTable; job: OldJob; onClose: () => void }) {
  const t = useT('aut');
  const { setParams } = useWindow();
  const [name, setName] = useState(() => (job.command ?? '').split(/\s+/).slice(0, 3).map((w, i) => (i === 0 ? w.split('/').at(-1)! : w)).join(' ').slice(0, 60));
  const [collect, setCollect] = useState(job.silent);
  const adopt = useAction<{ print?: string; line: number; name: string; collect: boolean }, Schedule>('automation.adopt', {
    faults: 'inline', done: (s) => t('tables.done', { name: s.name }), undo: (s) => ({ action: 'automation.give-back', input: { id: s.id, name: s.name } }), invalidate: 'automation.*',
    onDone: (s) => { onClose(); setParams({ schedule: s.id }); },
  });
  return (
    <Dialog open onClose={onClose} title={t('tables.adoptAsk')} description={t('tables.adoptBody')}>
      <Form submit={t('tables.verb')} onCancel={onClose} busy={adopt.busy} fault={adopt.fault} onSubmit={() => adopt.run({ print: table.print, line: job.line, name: name.trim(), collect })}>
        <p className="font-mono text-small [overflow-wrap:anywhere]">{job.text}</p>
        <Field label={t('tables.name')} required><TextInput value={name} onChange={setName} /></Field>
        {job.silent && <Checkbox checked={collect} onChange={setCollect} label={t('tables.collect')} hint={t('tables.collectHint')} />}
      </Form>
    </Dialog>
  );
}
