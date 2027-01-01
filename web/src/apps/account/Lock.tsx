import { Lock as LockIcon, MonitorPlay } from 'lucide-react';
import { useT } from '@/i18n';
import { ask, lockScreen, refreshMe, useAction, useWish } from '@/sdk';
import { Button, Checkbox, Field, Notice, Page, Section, Select, View } from '@/ui';

interface Options { minutes: number; most: number; shows: string; never: boolean; known: boolean }
const reads = ['iam.lock.options', 'settings.*'];
const times = [1, 5, 10, 15, 30, 60, 120, 240, 480, 0];

/** When the screen is locked, and what can be seen then (IAM-07). */
export default function Lock() {
  const t = useT('iam');
  const state = useWish<Options>('iam.lock.options', {}, { on: 'setting.changed' });
  const after = () => void refreshMe();
  const set = useAction<{ key: string; value: number | string }>('settings.personal.set', { invalidate: reads, done: () => t('lock.saved'), onDone: after });
  const never = useAction<{ never: boolean }>('iam.lock.never', { invalidate: reads, done: () => t('lock.saved'), onDone: after });
  const show = useAction('iam.display.start', { onDone: after });
  const display = async () => {
    if ((await ask({ title: t('display.ask'), body: t('display.askBody'), verb: t('display.start'), keep: t('display.keep') })) === 'yes') void show.run({});
  };
  return (
    <Page>
      <View state={state} skeleton="text">
        {(o) => (
          <div className="flex flex-col gap-6 p-4">
            <Section title={t('tabs.lock')}>
              <p className="mb-3 max-w-prose text-soft">{t('lock.about')}</p>
              <Button icon={LockIcon} onClick={() => void lockScreen()}>{t('lock.now')}</Button>
            </Section>
            <Field label={t('lock.after')} hint={o.most ? t('lock.most', { minutes: o.most }) : t('lock.afterHint')}>
              <Select value={String(o.minutes)} onChange={(v) => void set.run({ key: 'iam.lock-the-screen-after', value: Number(v) })}
                options={[...new Set([...times, o.minutes])].filter((m) => m === o.minutes || !o.most || (m > 0 && m <= o.most)).map((m) => ({ value: String(m), label: m ? t('lock.minutes', { minutes: m }) : t('lock.never') }))} />
            </Field>
            <Field label={t('lock.shows')} hint={t('lock.showsHint')}>
              <Select value={o.shows} onChange={(value) => void set.run({ key: 'iam.on-the-lock-screen', value })} options={(['nothing', 'clock', 'alerts'] as const).map((v) => ({ value: v, label: t(`lock.show.${v}`) }))} />
            </Field>
            {o.most === 0 && o.known && <Checkbox checked={o.never} onChange={(v) => void never.run({ never: v })} label={t('lock.neverHere')} hint={t('lock.neverHint')} />}
            {o.never && <Notice tone="warning">{t('lock.neverWarn')}</Notice>}
            <Section title={t('display.title')}>
              <p className="mb-3 max-w-prose text-soft">{t('display.about')}</p>
              <Button icon={MonitorPlay} busy={show.busy} onClick={() => void display()}>{t('display.start')}</Button>
            </Section>
          </div>
        )}
      </View>
    </Page>
  );
}
