import { Check, Copy, LoaderCircle, type LucideIcon } from 'lucide-react';
import { useEffect, useRef, useState, type ComponentPropsWithRef, type DragEvent, type MouseEvent, type ReactNode } from 'react';
import { copyText } from '@/sdk/files.ts';
import { cx, useCore } from './base.ts';
import { Tooltip } from './layers.tsx';

type Native = Omit<ComponentPropsWithRef<'button'>, 'disabled' | 'title' | 'type'>;

export interface ButtonProps extends Native {
  /** One primary button for each screen. */
  variant?: 'primary' | 'normal' | 'quiet' | 'danger';
  icon?: LucideIcon;
  small?: boolean;
  /** The action is running. The button keeps its place and does not react. */
  busy?: boolean;
  /** Not possible now, and why. Never switch a button off without a reason. */
  disabledReason?: string;
  submit?: boolean;
  children: ReactNode;
}

const looks = {
  primary: 'bg-accent text-on-accent font-semibold hover:brightness-110 active:brightness-95',
  danger: 'bg-danger text-on-danger font-semibold hover:brightness-110 active:brightness-95',
  normal: 'bg-raised text-ink border border-edge hover:bg-hover active:bg-sunken',
  quiet: 'text-ink hover:bg-hover active:bg-sunken',
};

export function Button({ variant = 'normal', icon: Icon, small, busy, disabledReason, submit, children, className, onClick, ...rest }: ButtonProps) {
  const off = busy || !!disabledReason;
  const b = (
    <button
      {...rest}
      type={submit ? 'submit' : 'button'}
      aria-disabled={off || undefined}
      aria-busy={busy || undefined}
      onClick={(e) => (off ? e.preventDefault() : onClick?.(e))}
      className={cx(
        'inline-flex max-w-full shrink-0 items-center justify-center gap-2 rounded-md whitespace-nowrap select-none',
        small ? 'min-h-6 px-2 text-small touch:min-h-9' : 'h-control px-3',
        looks[variant], disabledReason && 'opacity-55', className,
      )}
    >
      {busy ? <LoaderCircle size={16} className="turn" aria-hidden /> : Icon && <Icon size={16} aria-hidden />}
      <span className="truncate">{children}</span>
    </button>
  );
  return disabledReason ? <Tooltip text={disabledReason}>{b}</Tooltip> : b;
}

export interface IconButtonProps extends Native {
  icon: LucideIcon;
  /** Name for screen readers and the tooltip. */
  label: string;
  small?: boolean;
  pressed?: boolean;
  disabledReason?: string;
  /** Key combination shown in the tooltip. */
  keys?: string;
  /** Leaves out the tooltip, for example when a menu opens anyway. */
  plain?: boolean;
}

/** Only for symbols that everyone knows, or beside a visible word. */
export function IconButton({ icon: Icon, label, small, pressed, disabledReason, keys, plain, className, onClick, ...rest }: IconButtonProps) {
  const b = (
    <button
      {...rest}
      type="button"
      aria-label={label}
      aria-pressed={pressed}
      aria-disabled={!!disabledReason || undefined}
      onClick={(e) => (disabledReason ? e.preventDefault() : onClick?.(e))}
      className={cx('inline-flex shrink-0 items-center justify-center rounded-md text-soft hover:bg-hover hover:text-ink active:bg-sunken', small ? 'size-6 touch:size-9' : 'h-control w-control', pressed && 'bg-tint text-accent', disabledReason && 'opacity-55', className)}
    >
      <Icon size={small ? 14 : 18} aria-hidden />
    </button>
  );
  return plain ? b : <Tooltip text={disabledReason ?? label} keys={keys}>{b}</Tooltip>;
}

/** Looks like a link inside a text, acts inside NOVA. */
export function LinkButton({ children, className, ...rest }: Omit<Native, 'aria-disabled'> & { children: ReactNode }) {
  return (
    <button {...rest} type="button" className={cx('rounded-sm text-start text-accent underline decoration-1 underline-offset-2 hover:decoration-2', className)}>
      {children}
    </button>
  );
}

export function CopyButton({ text, label, small = true }: { text: string | (() => string); label?: string; small?: boolean }) {
  const c = useCore();
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const name = state === 'done' ? c('copy.done') : state === 'failed' ? c('copy.failed') : (label ?? c('copy.label'));
  return (
    <>
      <IconButton
        small={small}
        icon={state === 'done' ? Check : Copy}
        label={name}
        onClick={async (e) => {
          e.stopPropagation();
          setState((await copyText(typeof text === 'string' ? text : text())) ? 'done' : 'failed');
          clearTimeout(timer.current);
          timer.current = setTimeout(() => setState('idle'), 2000);
        }}
      />
      <span role="status" className="sr-only">{state === 'idle' ? '' : name}</span>
    </>
  );
}

/** A whole line of a list that can be pressed, and dragged if it stands for files. Its content names it, unless `label` does. */
export function LineButton({ label, title, current, expanded, inset = 0, children, ...on }: {
  label?: string; title?: string; current?: boolean; expanded?: boolean; inset?: 0 | 1; children: ReactNode;
  onClick: () => void; onAuxClick?: (e: MouseEvent) => void; onDragStart?: (e: DragEvent) => void;
}) {
  return (
    <button type="button" aria-label={label} title={title} aria-current={current || undefined} aria-expanded={expanded} draggable={!!on.onDragStart} data-inset-focus="" {...on}
      className={cx('flex min-h-8 w-full min-w-0 items-center gap-2 rounded-sm text-start hover:bg-hover', inset ? 'pl-7' : 'px-2')}>{children}</button>
  );
}
