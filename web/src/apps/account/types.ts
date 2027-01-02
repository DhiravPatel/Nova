export interface Account {
  person: { id: string; name: string; login: string; account: string; fullControl: string[] };
  passkeys: { id: string; name: string; host: string; here: boolean; blocked: boolean; createdAt: string; usedAt: string }[];
  apps: { id: string; name: string; createdAt: string; usedAt: string }[];
  password: { set: boolean; changedAt: string; shortest: number };
  recovery: { left: number; saved: boolean };
  passkeysPossible: boolean;
  onlyOwner: boolean;
  move?: MoveAsk;
}
export interface SessionRow { id: string; device: string; method: string; ip: string; mode: string; startedAt: string; seenAt: string; endsAt: string; current: boolean; locked: boolean; display?: boolean }
export interface Block { network: string; at: string; until: string; accounts: number; failures: number }
export interface AppSetup { id: string; secret: string; uri: string; picture: string[]; expiresAt: string }
export interface TokenRight { permission: string; scope: { kind: string; id?: string; env?: string; name?: string } }
export interface Token {
  id: string; name: string; rights: (TokenRight & { allows: string; held: boolean })[]; networks: string[]; days: number; createdAt: string; until: string;
  state: 'active' | 'paused'; pausedFor?: string; usedAt?: string; usedFrom?: string; usedBy?: string; unused: boolean; madeBy?: string;
}
export interface CompanionAsk { code: string; device: string; ip: string; agent: string; here: boolean; days: number }
export interface TokenMade { token: Token; secret: string }
export interface TokenChoices {
  rights: { permission: string; allows: string; risk: string; scopes: string[] }[];
  places: { scope: TokenRight['scope']; project?: string }[];
  longestDays: number; here: string;
}
export interface MoveAsk { host: string; passkeys: boolean }
interface Said { code: string; message: string; next?: string }
export interface MoveState {
  id: string; host: string; origin: string; passkeys: boolean; ask: string; by: string; at: string;
  people: { id: string; name: string; state: 'ready' | 'invited' | 'waiting'; until?: string; told?: boolean }[]; missing: number; late?: Said;
}
export interface News {
  id: string; device: string; ip: string; mode: string; method: string; at: string; strong: boolean; state: 'open' | 'mine' | 'other';
  sent: 'nowhere' | 'waiting' | 'sent' | 'failed'; here: boolean; active: boolean;
}
export interface Device { id: string; name: string; usedAt: string; here: boolean }
export interface Devices { news: News[]; devices: Device[]; channel: boolean; missing?: Said; when: 'device' | 'device-and-place'; suggest: boolean }
export interface Limit { idle: number; absolute: number }
export interface Limits { tunnel: Limit; public: Limit; roles: (Limit & { role: string })[]; display: number; lock: number }
export interface LimitsState { now: Limits; recommended: Limits; mode: string }
export interface Paused { kind: string; id: string; name: string; of?: string; at: string; usedAt?: string; triedAt?: string }
interface Numbers { sessions: number; people: number; tokens: number; others: number }
export interface EmergencyState {
  now: { id: string; reason: string; by: string; at: string; keep: string; tokens: string; numbers: Numbers; undoUntil: string } | null;
  paused: Paused[]; would: Numbers; mayEnd: boolean; stopped?: Said;
}
