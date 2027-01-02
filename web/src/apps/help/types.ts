/** Answers of internal/modules/hlp. */
export interface Span { kind: 'text' | 'label' | 'code' | 'link' | 'value' | 'keys'; text: string; to?: string }
export interface Block { kind: 'text' | 'heading' | 'question' | 'points' | 'steps'; parts?: Span[]; items?: Span[][] }
export interface Article { id: string; title: string; app?: string; module?: string; view?: string; blocks: Block[] }
export interface Short { id: string; title: string; app?: string; module?: string }
export interface Hit { kind: 'article' | 'setting' | 'command' | 'error'; id: string; title: string; text?: string; app?: string; at?: number; example?: string }
export interface SearchOut { answer?: { question: string; parts: Span[]; article: string; title: string }; results: Hit[]; close: string[]; says?: string; next?: string }
export interface Explained { code?: string; message: string; program?: string; more?: string; feature?: string; causes: string[]; effect: string; next: string; app?: string; module?: string }
export interface Before { at: string; title: string; object: { kind: string; id: string; name: string }; worked?: string; helped: string[] }
export interface ErrorOut { text: string; found: Explained[]; before: Before[]; says?: string; next?: string; parts: { text: string; why?: string }[] }
export type Kind = 'problem' | 'idea' | 'question' | 'hole';
export interface ReportIn { kind: Kind; did: string; expected: string; happened: string; code?: string; module?: string }
export interface Report { title: string; text: string; hole: boolean; because?: string; place: { issues: string; mail: string; key: string }; search?: string; open?: string; hidden: number }
export interface Attached { name: string; text: string; hidden: number }
export interface Point { version: string; kind: 'removed' | 'changed' | 'security' | 'new' | 'fixed'; module?: string; text: string; instead?: string; open?: string }
export interface News { version: string; points: Point[]; says?: string; next?: string; all: Point[] }
