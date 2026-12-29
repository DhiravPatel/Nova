export interface Account {
  person: { id: string; name: string; login: string; account: string; fullControl: string[] };
  passkeys: { id: string; name: string; host: string; here: boolean; blocked: boolean; createdAt: string; usedAt: string }[];
  apps: { id: string; name: string; createdAt: string; usedAt: string }[];
  password: { set: boolean; changedAt: string; shortest: number };
  recovery: { left: number; saved: boolean };
  passkeysPossible: boolean;
  onlyOwner: boolean;
}
export interface SessionRow { id: string; device: string; method: string; ip: string; mode: string; startedAt: string; seenAt: string; endsAt: string; current: boolean; locked: boolean }
export interface Person { id: string; name: string; login: string; state: string; account: string; roles: string[]; fullControl: string[]; strong: boolean; seenAt: string }
export interface LinuxAccount { name: string; fullName: string; home: string; shell: string; fullControl: string[]; usedBy: string }
export interface Block { network: string; at: string; until: string; accounts: number; failures: number }
export interface AppSetup { id: string; secret: string; uri: string; picture: string[]; expiresAt: string }
