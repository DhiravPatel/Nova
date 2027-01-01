import { useT, type T } from '@/i18n';
import { display } from '@/shared/names';
import { Notice, State } from '@/ui';
import type { Change } from './types.ts';

const dangerWord = (t: T, d: string) => (t.has(`danger.${d}`) ? t(`danger.${d}`) : display(d));
/** Database steps with what is dangerous about them, and the safe way in two releases (DEP-11). */
export function DatabaseSteps({ list, label }: { list: Change[]; label: string }) {
  const t = useT('dep');
  const risky = list.some((c) => c.dangers.length);
  return (
    <div className="flex flex-col gap-2">
      <ul aria-label={label} className="flex flex-col gap-2">
        {list.map((c) => (
          <li key={c.file || c.name} className="rounded-md border border-line p-2">
            <p className="font-mono text-small [overflow-wrap:anywhere]">{display(c.name)}</p>
            {c.dangers.map((d) => <p key={d}><State tone="danger">{dangerWord(t, d)}</State>{c.what && <span className="ml-2 font-mono text-small">{display(c.what)}</span>}</p>)}
            {c.unread && <p><State tone="warning">{t('danger.unread')}</State></p>}
          </li>
        ))}
      </ul>
      {risky && <Notice tone="warning" title={t('danger.title')}>{t('danger.two')}</Notice>}
    </div>
  );
}
