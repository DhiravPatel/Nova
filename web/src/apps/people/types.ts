import type { AccessScope } from '@/ui';

/** The shapes of docs/api-people.md. */
export type ScopeKind = 'everything' | 'project' | 'environment' | 'folder' | 'container' | 'database' | 'service';
export interface Scope extends AccessScope { kind: ScopeKind }
export type Role = 'Owner' | 'Administrator' | 'Developer' | 'Operator' | 'Viewer' | 'Guest';
export type Remind = 'remind' | 'offer';
export interface Access {
  id: string; role?: Role; permission?: string; scope: Scope; except: Scope[]; since: string; until?: string; remind: Remind; by: string; reason?: string;
  raised?: boolean; empty?: boolean; endedAt?: string; endedBy?: string; endedWhy?: 'removed' | 'replaced' | 'expired' | 'handover';
  /** The update to scopes left this right as wide as it was; somebody should look at it. */
  review?: 'no-projects' | 'guest';
}
export interface Person {
  id: string; name: string; login: string; state: 'active' | 'suspended'; account: string; roles: Role[]; fullControl: string[]; strong: boolean; seenAt: string;
  access: Access[]; self: boolean; may: boolean; onlyOwner: boolean; endsAt?: string;
}
export interface PersonPage { person: Person; history: Access[]; sessions: number }
export interface Permission { name: string; allows: string; risky: boolean }
export interface RoleInfo { name: Role; people: number; permissions: Permission[]; whole: boolean; needsEnd: boolean; mayGive: boolean; why?: 'above' | 'owner' }
export interface ScopeChoice { scope: Scope; includes: { kind: string; count: number }[]; projectName?: string }
export interface Look { gains: Permission[]; loses: Permission[]; empty: boolean; outside?: string; fullControl: boolean; terminal: boolean }
export interface AccountChoice { how: 'new' | 'existing' | 'none'; name?: string }
export interface Invitation {
  id: string; name: string; email?: string; by: string; role: Role; scope: Scope; except: Scope[]; accessUntil?: string; account: AccountChoice;
  createdAt: string; until: string; openedAt?: string; state: 'open' | 'expired' | 'withdrawn' | 'declined' | 'accepted'; person?: string;
}
export interface Invitations { invitations: Invitation[]; tunnel: boolean; mail: boolean; standard: { role: Role; hours: number } }
export interface Invited { invitation: Invitation; token: string; extended: boolean; tunnel: boolean }
export interface Wanted {
  id: string; person: { id: string; name: string }; permission: string; allows: string; object: { kind: string; id?: string; name?: string; project?: string; projectName?: string; env?: string };
  hours: number; reason: string; action?: string; back?: string; at: string; state: 'open' | 'granted' | 'declined' | 'expired' | 'withdrawn';
  answeredBy?: string; answeredAt?: string; note?: string; mine: boolean; mayAnswer: boolean; strong: boolean; wider: Role[]; until?: string;
  /** What a yes gives. It can be more than the object. */
  covers?: Scope;
}
export interface Requests { requests: Wanted[]; approvers: number }
export interface Named { id: string; name: string }
export interface Leaving {
  sessions: number; access: number; projects: (Named & { account: string })[]; apps: Named[]; plans: Named[]; schedules: Named[]; secrets: (Named & { project: string })[];
  programs: { id: string; start: string; name: string; project?: string }[]; account: string; fullControl: string[]; others: Named[];
}
export interface Suspended { ended: number; locked: boolean; stopped: number; left: { name: string }[] }
export interface Removed extends Suspended { handedOver: { kind: string; name: string }[]; secrets: number }
export interface Offer {
  id: string; from: Named; to: Named; how: 'add' | 'replace'; role?: 'Administrator' | 'Viewer' | ''; at: string; until: string;
  state: 'open' | 'accepted' | 'declined' | 'withdrawn' | 'expired'; toMe: boolean; fromMe: boolean;
}
export interface Ownership { owners: Named[]; offers: Offer[]; notIncluded: ('cloud' | 'domain' | 'code' | 'backup-key' | 'ssh')[] }
/** `groups` are the further groups; without them the dialog for groups is not offered. */
export interface LinuxAccount { name: string; fullName: string; home: string; shell: string; fullControl: string[]; usedBy: string; groups?: string[] }
