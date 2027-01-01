import { ArrowLeft, Download } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, notifyFault, saveText, useCan, useWindow, useWish, wish } from '@/sdk';
import { Button, Dialog, IconButton, KeyValue, Notice, Page, Toolbar, View } from '@/ui';
import { EntryDialog } from './Entry.tsx';
import { useLog } from './log.ts';
import { Sentences } from './Sentences.tsx';
import type { Entry, Page as Answer, Report } from './types.ts';

const MOST_PAGES = 200; // of 500 entries

/** Collects the whole report. The server answers in pages, so that a long log costs little. */
async function collect(person: string | undefined, report: Report) {
  const entries: Entry[] = [];
  let before = 0;
  for (let i = 0; i < MOST_PAGES; i++) {
    const p: Answer = await wish(person ? 'audit.list' : 'audit.mine', { ...(person && { person }), before, limit: 500 }, { reading: true });
    entries.push(...p.entries);
    if (!p.next) return { ...report, complete: true, entries };
    before = p.next;
  }
  return { ...report, complete: false, entries };
}

/** What is stored about a person (AUD-06). Without `person` it is about oneself. */
export function ReportDialog({ person, onClose }: { person?: string; onClose: () => void }) {
  const t = useT('audit');
  const state = useWish<Report>('audit.about', person ? { person } : {});
  const [busy, setBusy] = useState(false);
  const save = async () => {
    if (!state.data) return;
    setBusy(true);
    try {
      saveText(`audit-log-${(state.data.name || 'person').toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '-')}.json`, JSON.stringify(await collect(person, state.data), null, 2), 'application/json');
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onClose={onClose} title={person ? t('mine.aboutPerson', { name: state.data?.name || t('somebody') }) : t('mine.about')}
      footer={<Button variant="primary" icon={Download} busy={busy} disabledReason={state.data ? undefined : t('mine.empty')} onClick={() => void save()}>{t('mine.save')}</Button>}>
      <View state={state} skeleton="text">
        {(r) => (
          <KeyValue items={[
            { label: t('mine.actions'), value: format.number(r.actions) },
            { label: t('mine.others'), value: format.number(r.about) },
            ...(r.firstAt ? [{ label: t('mine.span'), value: t('mine.spanValue', { from: format.date(r.firstAt), to: format.date(r.lastAt) }) }] : []),
            { label: t('mine.addresses'), value: r.addresses.length ? <ul>{r.addresses.map((a) => <li key={a.ip}>{t('mine.addressLine', { ip: a.ip, date: format.date(a.lastAt) })}</li>)}</ul> : t('mine.noAddresses') },
            { label: t('mine.rule'), value: t('mine.ruleValue', { days: r.rule.keepDays, addresses: r.rule.addresses }) },
          ]} />
        )}
      </View>
    </Dialog>
  );
}

export function Mine() {
  const t = useT('audit');
  const { setParams } = useWindow();
  const log = useLog('audit.mine', { limit: 100 });
  const whole = useCan('audit.read');
  const [entry, setEntry] = useState<Entry | null>(null);
  const [about, setAbout] = useState(false);
  return (
    <Page toolbar={
      <Toolbar label={t('mine.title')}>
        {whole && <IconButton icon={ArrowLeft} label={t('app.title')} onClick={() => setParams({ mine: undefined })} />}
        <h1 className="min-w-0 truncate font-semibold">{t('mine.title')}</h1>
        <Toolbar.Space />
        <Button onClick={() => setAbout(true)}>{t('mine.about')}</Button>
      </Toolbar>
    }>
      <View state={log.state} isEmpty={(l) => !l.length && !log.more} empty={{ title: t('mine.empty') }}>
        {(l) => (
          <div className="h-full overflow-y-auto">
            <div className="p-(--pad)"><Notice>{t('mine.body')}</Notice></div>
            <Sentences entries={l} onOpen={setEntry} />
            {log.more && <div className="p-(--pad)"><Button busy={log.busy} onClick={log.load}>{t('older')}</Button></div>}
          </div>
        )}
      </View>
      {entry && <EntryDialog id={entry.id} known={entry} onClose={() => setEntry(null)} />}
      {about && <ReportDialog onClose={() => setAbout(false)} />}
    </Page>
  );
}
