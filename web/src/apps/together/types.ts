import type { Fault, ObjectRef } from '@/sdk';

export interface Named { person: string; name: string }
export interface Comment { id: string; object: ObjectRef; gone?: boolean; line?: number; anchor?: string; body: string; by: string; mine: boolean; at: string; editedAt?: string; doneBy?: string; doneAt?: string; mentions: Named[] }
export interface Comments { comments: Comment[]; open: number }
export interface Reader extends Named { sees: boolean }

export interface Entry { at: string; name: string; says: string; by?: string; object: ObjectRef; count: number; times: string[] }
export interface Activity { entries: Entry[]; people: string[]; more: boolean; empty?: Fault; longer?: number; weekly: boolean }

export type May = 'type' | 'watch';
export interface Member extends Named { may: May | 'own'; here: boolean; colour: number; typing: boolean }
export interface Share { id: string; title: string; shell?: string; mine: boolean; may: May | 'own'; raised: boolean; until: string; owner: string; held: boolean; people: Member[]; ended?: string }

export type Help = 'see' | 'together' | 'alone';
export interface Deed { action: string; object: string; count: number; at: string; failed?: boolean }
export interface Visit { did: Deed[]; more: boolean; secrets: { id: string; name: string; env: string; seen: boolean }[] }
export interface Helper { id: string; name: string; person?: string; project: ObjectRef; may: Help; host: string; state: 'invited' | 'here' | 'over'; createdAt: string; until: string; joinedAt?: string; endedAt?: string; endedBy?: string; report?: Visit }
export interface Project { id: string; name: string }
