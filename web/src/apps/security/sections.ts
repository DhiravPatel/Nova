import { Ban, DoorOpen, KeyRound, Radar, SquareTerminal, type LucideIcon } from 'lucide-react';
import type { ComponentType } from 'react';
import { Blocks } from './Blocks.tsx';
import { Firewall } from './Firewall.tsx';
import { Keys } from './Keys.tsx';
import { Outside } from './Outside.tsx';
import { Ssh } from './Ssh.tsx';

/** One part of the Security Center. Its title is the text section.<id>. */
export interface SectionDef { id: string; icon: LucideIcon; view: ComponentType }

/** A new part is one line here, its file and its texts. The first one opens at the start. */
export const sections: SectionDef[] = [
  { id: 'firewall', icon: DoorOpen, view: Firewall },
  { id: 'outside', icon: Radar, view: Outside },
  { id: 'ssh', icon: SquareTerminal, view: Ssh },
  { id: 'keys', icon: KeyRound, view: Keys },
  { id: 'blocks', icon: Ban, view: Blocks },
];
