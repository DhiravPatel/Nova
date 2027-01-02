import { Ban, Bug, CloudCog, DoorOpen, FileLock2, Gauge, KeyRound, LogIn, Radar, SquareTerminal, UsersRound, type LucideIcon } from 'lucide-react';
import type { ComponentType } from 'react';
import { Accounts } from './Accounts.tsx';
import { Blocks } from './Blocks.tsx';
import { Firewall } from './Firewall.tsx';
import { Identity } from './Identity.tsx';
import { Keys } from './Keys.tsx';
import { Outside } from './Outside.tsx';
import { Score } from './Score.tsx';
import { Secrets } from './Secrets.tsx';
import { Signins } from './Signins.tsx';
import { Ssh } from './Ssh.tsx';
import { Weaknesses } from './Weaknesses.tsx';

/** One part of the Security Center. Its title is the text section.<id>. Who lacks `permission` does not see it. */
export interface SectionDef { id: string; icon: LucideIcon; view: ComponentType; permission?: string }

/** A new part is one line here, its file and its texts. The first one opens at the start. */
export const sections: SectionDef[] = [
  { id: 'score', icon: Gauge, view: Score },
  { id: 'firewall', icon: DoorOpen, view: Firewall },
  { id: 'outside', icon: Radar, view: Outside },
  { id: 'ssh', icon: SquareTerminal, view: Ssh },
  { id: 'keys', icon: KeyRound, view: Keys },
  { id: 'blocks', icon: Ban, view: Blocks },
  { id: 'signins', icon: LogIn, view: Signins },
  { id: 'accounts', icon: UsersRound, view: Accounts, permission: 'security.accounts' },
  { id: 'weaknesses', icon: Bug, view: Weaknesses, permission: 'security.scan' },
  { id: 'secrets', icon: FileLock2, view: Secrets, permission: 'security.scan' },
  { id: 'identity', icon: CloudCog, view: Identity },
];
