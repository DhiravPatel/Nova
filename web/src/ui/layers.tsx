import { Check, ChevronRight, X, type LucideIcon } from 'lucide-react';
import { ContextMenu as CM, Dialog as D, DropdownMenu as DM, Popover as P, Tooltip as TT } from 'radix-ui';
import { useState, type ReactElement, type ReactNode } from 'react';
import { cx, useCore } from './base.ts';
import { Keys } from './keys.tsx';

/** A short explanation on pointing and on focus. Never the only place of something important. */
export function Tooltip({ text, keys, children, side }: { text: string; keys?: string; children: ReactElement; side?: 'top' | 'right' | 'bottom' | 'left' }) {
  return (
    <TT.Provider delayDuration={450} skipDelayDuration={200}>
      <TT.Root>
        <TT.Trigger asChild>{children}</TT.Trigger>
        <TT.Portal>
          <TT.Content side={side} sideOffset={6} collisionPadding={8} className="appear z-(--z-tip) flex max-w-72 items-center gap-2 rounded-md bg-ink px-2 py-1 text-small text-panel shadow-layer">
            {text}
            {keys && <Keys keys={keys} plain />}
          </TT.Content>
        </TT.Portal>
      </TT.Root>
    </TT.Provider>
  );
}

export interface DialogProps {
  open: boolean;
  /** Escape, the cross, or a click beside it. */
  onClose: () => void;
  title: string;
  /** One or two sentences below the title. */
  description?: ReactNode;
  children?: ReactNode;
  footer?: ReactNode;
  size?: 'small' | 'normal' | 'large';
  /** A click beside it does nothing, for forms with much text. */
  sticky?: boolean;
  alert?: boolean;
}

export function Dialog({ open, onClose, title, description, children, footer, size = 'normal', sticky, alert }: DialogProps) {
  const c = useCore();
  return (
    <D.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <D.Portal>
        <D.Overlay className="appear fixed inset-0 z-(--z-dialog) bg-[rgb(8_14_22/0.45)]" />
        <D.Content
          role={alert ? 'alertdialog' : 'dialog'}
          data-modal=""
          onPointerDownOutside={(e) => sticky && e.preventDefault()}
          {...(description ? {} : { 'aria-describedby': undefined })}
          className={cx(
            'rise fixed z-(--z-dialog) flex max-h-[calc(100dvh-2rem)] flex-col bg-raised shadow-layer outline-none',
            'inset-x-0 bottom-0 rounded-t-lg pb-[env(safe-area-inset-bottom)] sm:inset-x-auto sm:top-[12dvh] sm:bottom-auto sm:left-1/2 sm:-ml-[calc(var(--w)/2)] sm:max-h-[80dvh] sm:w-(--w) sm:rounded-lg sm:pb-0',
            { small: '[--w:26rem]', normal: '[--w:34rem]', large: '[--w:min(56rem,92vw)]' }[size],
          )}
        >
          <div className="px-6 pt-4 pr-12">
            <D.Title className="text-title font-semibold text-balance [overflow-wrap:anywhere]">{title}</D.Title>
            {description && <D.Description asChild><div className="mt-1 text-soft">{description}</div></D.Description>}
          </div>
          {children && <div className="min-h-0 overflow-y-auto px-6 pt-4 pb-6" tabIndex={-1}>{children}</div>}
          {footer && <div className="flex flex-wrap justify-end gap-2 border-t border-line px-6 py-3">{footer}</div>}
          <D.Close aria-label={c('close')} className="absolute top-3 right-3 flex h-control w-control items-center justify-center rounded-md text-soft hover:bg-hover hover:text-ink">
            <X size={18} aria-hidden />
          </D.Close>
        </D.Content>
      </D.Portal>
    </D.Root>
  );
}

const layer = 'drop z-(--z-menu) rounded-md bg-raised shadow-layer outline-none';

export function Popover({ trigger, label, children, open, onOpenChange, align = 'start', width = '20rem' }: {
  trigger: ReactElement; label: string; children: ReactNode; open?: boolean; onOpenChange?: (o: boolean) => void; align?: 'start' | 'center' | 'end'; width?: string;
}) {
  return (
    <P.Root open={open} onOpenChange={onOpenChange}>
      <P.Trigger asChild>{trigger}</P.Trigger>
      <P.Portal>
        <P.Content aria-label={label} align={align} sideOffset={6} collisionPadding={8} style={{ width }} className={cx(layer, 'max-h-(--radix-popover-content-available-height) max-w-[calc(100vw-1rem)] overflow-y-auto p-3')}>
          {children}
        </P.Content>
      </P.Portal>
    </P.Root>
  );
}

export type MenuItem =
  | 'divider'
  | {
      label: string;
      icon?: LucideIcon;
      run?: () => unknown;
      danger?: boolean;
      /** Not possible now, and why; the reason is shown below the word. */
      disabledReason?: string;
      /** Shows a mark, for choices. */
      checked?: boolean;
      /** Only shown; the shortcut itself comes from useShortcut. */
      keys?: string;
      items?: MenuItem[];
    };

const itemClass = 'flex min-h-8 cursor-default items-center gap-2 rounded-sm px-2 py-1 outline-none select-none data-highlighted:bg-hover touch:min-h-11';
type Parts = Pick<typeof DM, 'Item' | 'CheckboxItem' | 'Separator' | 'Sub' | 'SubTrigger' | 'SubContent' | 'Portal'>;

function Items({ items, parts: M }: { items: MenuItem[]; parts: Parts }) {
  const marks = items.some((i) => i !== 'divider' && i.checked !== undefined);
  return items.map((it, i) => {
    if (it === 'divider') return <M.Separator key={i} className="mx-2 my-1 h-px bg-line" />;
    const Icon = it.icon;
    const inner = (
      <>
        {marks && <span className="w-4">{it.checked && <Check size={16} aria-hidden />}</span>}
        {Icon && <Icon size={16} aria-hidden className={it.danger ? '' : 'text-soft'} />}
        <span className="min-w-0 flex-1">
          <span className="block truncate">{it.label}</span>
          {it.disabledReason && <span className="block text-small text-soft">{it.disabledReason}</span>}
        </span>
        {it.keys && <Keys keys={it.keys} plain />}
      </>
    );
    const cls = cx(itemClass, it.danger && 'text-danger');
    if (it.items) {
      return (
        <M.Sub key={i}>
          <M.SubTrigger className={cls}>{inner}<ChevronRight size={16} aria-hidden className="text-soft" /></M.SubTrigger>
          <M.Portal><M.SubContent className={cx(layer, 'min-w-44 p-1')}><Items items={it.items} parts={M} /></M.SubContent></M.Portal>
        </M.Sub>
      );
    }
    const pick = (e: Event) => (it.disabledReason ? e.preventDefault() : void it.run?.());
    return it.checked === undefined
      ? <M.Item key={i} aria-disabled={!!it.disabledReason || undefined} onSelect={pick} className={cls}>{inner}</M.Item>
      : <M.CheckboxItem key={i} checked={it.checked} aria-disabled={!!it.disabledReason || undefined} onSelect={pick} className={cls}>{inner}</M.CheckboxItem>;
  });
}

const menuBox = cx(layer, 'max-w-80 min-w-44 overflow-y-auto p-1');

/** A button that opens a list of actions. */
export function Menu({ trigger, items, label, align = 'start', side, header }: {
  trigger: ReactElement; items: MenuItem[] | (() => MenuItem[]); label?: string; align?: 'start' | 'center' | 'end'; side?: 'top' | 'right' | 'bottom' | 'left'; header?: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  return (
    <DM.Root open={open} onOpenChange={setOpen} modal={false}>
      <DM.Trigger asChild>{trigger}</DM.Trigger>
      <DM.Portal>
        <DM.Content aria-label={label} align={align} side={side} sideOffset={4} collisionPadding={8} className={cx(menuBox, 'max-h-(--radix-dropdown-menu-content-available-height)')} onClick={(e) => e.stopPropagation()}>
          {header && <div className="px-2 pt-1 pb-2">{header}</div>}
          {open && <Items items={typeof items === 'function' ? items() : items} parts={DM} />}
        </DM.Content>
      </DM.Portal>
    </DM.Root>
  );
}

/** Actions on a right click, a long touch or the menu key. Everything in it must also be reachable in another way. */
export function ContextMenu({ children, items }: { children: ReactElement; items: () => MenuItem[] }) {
  const [list, setList] = useState<MenuItem[]>([]);
  return (
    <CM.Root modal={false} onOpenChange={(o) => o && setList(items())}>
      <CM.Trigger asChild>{children}</CM.Trigger>
      {list.length > 0 && (
        <CM.Portal>
          <CM.Content collisionPadding={8} className={cx(menuBox, 'max-h-(--radix-context-menu-content-available-height)')}>
            <Items items={list} parts={CM as unknown as Parts} />
          </CM.Content>
        </CM.Portal>
      )}
    </CM.Root>
  );
}
