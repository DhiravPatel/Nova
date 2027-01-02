import type { Fault } from '@/sdk';

export type Who = 'everyone' | 'private' | 'list' | 'nobody';
export interface Reach { who: Who | 'unknown'; from: string[]; except: string[]; v4?: string; v6?: string }
export interface Wish { proto: string; port: number; who: Who; from: string[]; until?: string; then?: { who: Who; from: string[] }; reason?: string; by?: string; at: string }
export interface Door {
  proto: 'tcp' | 'udp'; port: number; program: string; unit: string; account: string; addresses: string[]; listens: boolean; container: boolean; inside: boolean;
  reach: Reach; before: Reach; wish?: Wish; kind: { id: string; class: string }; danger: boolean; meant?: boolean;
}
export interface Own { basis: boolean; doors: Wish[] }
export interface Firewall {
  manager: 'none' | 'nova' | 'ufw' | 'firewalld' | 'rules'; name: string; usable: boolean; own: Own; loaded: boolean; doors: Door[]; rest: Reach; unread: number; cut: boolean; ssh: number[]; peers: string[]; mine?: string;
  shared: { port: number; kind: string; audience: string; may: string; password: boolean; by: string; until: string }[];
}
export interface Consent { on: boolean; by?: string; at?: string }
export interface DoorKey { proto: string; port: number }
export interface DoorIn extends DoorKey { who: Who | 'others'; from: string[]; until?: string; reason: string; except?: boolean }
export interface Plan { lost: { address: string; port: number }[]; blocked: DoorKey[]; closes: DoorKey[]; opens: DoorKey[]; tool: string; before: Own; after: Own }
export interface Change { id: string; kind: 'firewall' | 'ssh'; began: string; until: string; left: number; state: 'waiting' | 'confirmed' | 'returned' | 'broken'; reason?: string; settled?: string; trouble: string[] }
export interface Changes { changes: Change[]; minutes: number }
export interface Past { id: string; at: string; name: string; reason: string; state: Change['state']; old?: Choice; new?: Choice; doors: { door: string; who: string; from: string[] }[] }

export interface Found { address: string; port: number; open: boolean; http?: number; program: string; kind: { id: string; class: string }; expected: string; verdict: 'fine' | 'unexpected' | 'danger' | 'stranger' | 'shielded' }
export interface Result { at: string; range: string; addresses: { address: string; answered: boolean }[]; doors: Found[] }
export interface Outside { result?: Result; addresses: string[] }
export interface Begun { command: string; addresses: string[]; ports: number; until: string }

export interface Choice { passwords: 'allow' | 'refuse'; root: 'refuse' | 'key' | 'allow'; methods: 'compatible' | 'modern'; except: string[]; rootFrom: string[] }
export interface Account { name: string; full: boolean; secret: boolean; mayPassword: boolean; mayEnter: boolean; keys: number; byKey?: string; byWord?: string }
export interface Ssh {
  present: boolean; ports: number[]; passwords: Choice['passwords']; root: Choice['root']; methods: Choice['methods']; own?: Choice; accounts: Account[];
  files: { path: string; by?: string; sets: string[] }[]; keysFrom?: string; steps?: string; agents: string[]; since: string;
}
export interface SshPlan { noKey: string[]; silent: string[]; ways: string[]; overruled: string[]; rootUsed: boolean }

export interface Use { account: string; method: string; from: string; count: number; last: string }
export interface Place { account: string; file: string; line: number; comment: string; options: string[]; own: boolean; over: boolean; by?: string }
export interface Key {
  fingerprint: string; kind: string; bits: number; weak: boolean; authority: boolean; refused: boolean; places: Place[];
  owner: string; person?: string; gone: boolean; since?: string; uses: Use[]; removable: boolean;
}
export interface Gone { id: string; fingerprint: string; way: 'removed' | 'refused'; accounts: string[]; owner: string; at: string; by: string; until: string }
export interface Keys { keys: Key[]; unread: string[]; keysFrom?: string; agents: string[]; since: string; cut: boolean; gone: Gone[]; people: { id: string; name: string; account: string }[]; accounts: string[]; account: string }
export interface HostKey { key: string; kind: string; fingerprint: string }
export interface KeyIn { account: string; key: string; person: string; owner: string; from: string[]; until?: string; tunnel: boolean }

export interface Block { net: string; service: 'ssh' | 'nova' | 'hand'; at: string; until: string; times: number; by?: string; reason?: string; failures: number; accounts: number }
export interface Blocks {
  blocks: Block[]; total: number; spared: { net: string; service: string; at: string; failures: number; accounts: number; why: 'person' | 'ssh' | 'list' }[];
  never: { net: string; note: string; by?: string; fixed: boolean }[]; watching: { ssh: boolean; nova: boolean }; after: number; minutes: number;
  doormen: { name: string; list: string[] }[]; usable: boolean; trouble?: string; slow?: string; failures: number; networks: number; mine?: string;
}

/** A decision to leave something as it is, with its end (SEC-01, 08, 10). */
export interface Aside { until: string; reason: string; by: string; at: string }
export interface AsideIn { key: string; until: string; reason: string }
export interface Ref { kind: string; id: string; name: string }
export type Severity = 'low' | 'medium' | 'high' | 'critical' | 'unknown';
export type Data = Record<string, unknown>;

export interface Point { key: string; check: string; severity: Severity; object: Ref; data: Data; section: string; feature: string; old?: boolean; aside?: Aside }
export interface Brief { check: string; severity: Severity; name: string; data: Data }
export interface PastScore { at: string; score: number; complete: boolean; level: string; why: { new: Brief[]; solved: Brief[]; level: boolean; aside: boolean } }
export interface Score {
  at: string; level: 'personal' | 'public' | 'strict'; own: boolean; score?: number; open: Point[]; aside: Point[]; lower: Point[];
  checks: number; fine: string[]; missing: { name: string; feature: string; why?: string }[]; problem?: Fault; past: PastScore[];
}

export interface Visit {
  id: string; kind: 'nova' | 'ssh' | 'console' | 'raise'; account: string; person: string; name: string; key: boolean; from: string; method: string; as: string; program: string; device: string;
  at: string; last: string; ended: string; count: number; failed: boolean; full: boolean; marks: string[]; answer: '' | 'asked' | 'mine' | 'other'; mine: boolean;
}
export interface Visits {
  visits: Visit[]; more: boolean; failures: { day: string; service: string; count: number; origins: number }[]; gaps: { from: string; to: string; start: boolean }[]; problem?: Fault; since: string; trouble: string;
}

export type Know = 'yes' | 'no' | 'unknown';
export interface WeakEntry {
  key: string; layer: 'system' | 'project' | 'restart'; name: string; project?: Ref; version: string; to: string; fix: 'update' | 'waiting' | 'none' | 'restart'; packages: string[]; count: number; holes: string[]; title: string;
  severity: Severity; attacked: string[]; running: Know; world: Know; users: string[]; programs: string[]; urgency: 'now' | 'soon' | 'later'; reasons: string[]; aside?: Aside;
}
export interface WeakSettings { outside: boolean; urgent: string[] }
export interface Weak {
  at: string; system: string; compared: number; left: number; dataAt: string; attacks: string; listsAt: string; trouble: string; entries: WeakEntry[]; settings: WeakSettings; supported: boolean; problem?: Fault; unchecked: Ref[];
}

export interface Search { at: string; where: string[]; by: string; files: number; fine: number; unread: number; large: number; cut: boolean }
export interface Find {
  id: string; path: string; place: string; project?: Ref; kinds: string[]; line: number; who: 'internet' | 'web' | 'accounts' | 'group'; group: string; url: string; example: boolean; asked: boolean; account: string;
  first: string; last: string; state: 'open' | 'closed'; closedAt: string; byNova: boolean; still: boolean; mine: boolean; other?: boolean; harmless?: Aside;
  /** The address at which the proxy refuses the path; `blocks`: this person can change that. */
  blocked?: string; blocks?: boolean;
}
export interface Finds { finds: Find[]; last?: Search; weekly?: Search; problem?: Fault }

export interface Person { id: string; name: string; account: string }
export interface LinuxAccount {
  name: string; uid: number; kind: 'person' | 'service' | 'root' | 'nova'; full: string; home: string; shell: string; login: boolean; password: 'set' | 'none' | 'empty' | 'unknown'; changed?: string; ended: boolean; locked: boolean;
  groups: string[]; strong: string[]; standard?: string; running: number; people: Person[]; seen: string; marks: string[]; fixed?: string;
}
export interface Rule {
  kind: 'user' | 'group' | 'everyone' | 'other'; name: string; not?: boolean; missing: boolean; accounts: string[]; as: string[]; commands: { text: string; except?: boolean; root?: string }[]; free: boolean; all: boolean; root: boolean; hosts: string[]; files: string[];
}
export interface Accounts { accounts: LinuxAccount[]; rules: Rule[]; rulesProblem?: string; files: string[]; problem?: Fault; changes: { id: string; at: string; account: string; what: 'locked' | 'group'; group?: string; by: string }[]; since: string }

export interface Asker { account?: string; address?: string; since: string; always: boolean; allowed: boolean }
export interface IdentityIn { allow: 'nobody' | 'chosen' | 'all'; accounts: string[]; containers: boolean; known: string[]; reason: string }
export interface Identity {
  provider: string; state: 'elsewhere' | 'none' | 'unknown' | 'there'; role: string; wide: string[]; older: Know; secrets: string[]; usable: boolean; active: boolean;
  choice?: { allow: IdentityIn['allow']; accounts: string[]; containers: boolean; at: string; by: string }; askers: Asker[]; accounts: string[];
}
