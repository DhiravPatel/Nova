import { SquareTerminal } from 'lucide-react';
import { useT } from '@/i18n';
import { format, helpState, notify, useAction, useRecent, useStore, useWish, type Recent } from '@/sdk';
import { CommandLines, Disclosure, Empty, FaultNotice, Skeleton, Switch, type CommandOut } from '@/ui';

/** What was done on this page, as one would have typed it (HLP-01). */
export function Commands() {
  const t = useT('hlp');
  const h = useStore(helpState);
  const list = useRecent().filter((r) => h?.commands.includes(r.action));
  const learn = useAction<{ key: string; value: boolean }>('settings.personal.set', {
    // The switch follows at once; the event of the change confirms it.
    onDone: (_, i) => { helpState.set((x) => x && { ...x, learning: i.value }); notify({ text: t(i.value ? 'commands.on' : 'commands.off'), undo: () => learn.run({ key: i.key, value: !i.value }) }); },
  });
  return (
    <div className="h-full overflow-y-auto p-(--pad)">
      <div className="flex max-w-prose flex-col gap-4">
        <Switch checked={!!h?.learning} onChange={(value) => void learn.run({ key: 'hlp.learning-mode', value })} label={t('commands.learning')} hint={t('commands.learningHint')} />
        {list.length === 0 ? <Empty icon={SquareTerminal} title={t('commands.none')} body={t('commands.noneBody')} /> : (
          <ul className="flex flex-col divide-y divide-line">{list.map((r) => <li key={r.id} className="py-2"><One r={r} /></li>)}</ul>
        )}
      </div>
    </div>
  );
}

function One({ r }: { r: Recent }) {
  const t = useT('hlp');
  const s = useWish<CommandOut>('hlp.command', { action: r.action, input: r.input });
  if (!s.data) return s.fault ? <FaultNotice fault={s.fault} retry={s.retry} /> : <Skeleton shape="text" count={1} />;
  return (
    <Disclosure title={`${s.data.title} · ${format.time(r.at)}`}>
      <CommandLines out={s.data} />
      {r.less && <p className="mt-2 text-small text-soft">{t('commands.less')}</p>}
    </Disclosure>
  );
}
