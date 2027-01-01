import { cx } from './base.ts';

/** Clearly different, and each readable below white text. The same as those of servers. */
export const envColours = { graphite: '#4a5766', blue: '#2257b8', teal: '#0e7077', green: '#1f7a43', amber: '#8a5a00', orange: '#b54708', red: '#b42318', magenta: '#a81e6b' };

/** The label of an environment: pattern, colour and word, always all three. Production is filled, so that nobody takes it for another one. */
export function EnvLabel({ label, colour, kind }: { label: string; colour: string; kind: 'production' | 'test' | 'development' }) {
  const color = envColours[colour as keyof typeof envColours] ?? envColours[kind === 'production' ? 'red' : kind === 'test' ? 'teal' : 'graphite'];
  const strong = kind === 'production';
  return (
    <span className={cx('inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-sm text-small', strong ? 'pr-1.5 font-semibold text-[#fff]' : 'border border-line pr-1.5')} style={strong ? { backgroundColor: color } : undefined}>
      <span aria-hidden className="server-pattern h-5 w-4 shrink-0 rounded-l-sm" data-pattern={{ production: 'production', test: 'test', development: 'custom' }[kind]} style={{ backgroundColor: color }} />
      <span className="truncate">{label}</span>
    </span>
  );
}
