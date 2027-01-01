export type Who = 'everyone' | 'private' | 'list' | 'nobody';
export interface Reach { who: Who | 'unknown'; from: string[]; except: string[]; v4?: string; v6?: string }
export interface Wish { proto: string; port: number; who: Who; from: string[]; until?: string; then?: { who: Who; from: string[] }; reason?: string; by?: string; at: string }
export interface Door {
  proto: 'tcp' | 'udp'; port: number; program: string; unit: string; account: string; addresses: string[]; listens: boolean; container: boolean; inside: boolean;
  reach: Reach; before: Reach; wish?: Wish; kind: { id: string; class: string }; danger: boolean;
}
export interface Own { basis: boolean; doors: Wish[] }
export interface Firewall {
  manager: 'none' | 'nova' | 'ufw' | 'firewalld' | 'rules'; name: string; usable: boolean; own: Own; loaded: boolean; doors: Door[]; rest: Reach; unread: number; cut: boolean; ssh: number[]; peers: string[]; mine?: string;
}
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
