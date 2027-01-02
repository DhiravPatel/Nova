import { store } from './store.ts';

/** How times and numbers are written for this person (SET-07). Empty: NOVA's own forms, and the zone of this device. */
export interface Region {
  /** Two letters, such as "IN". */
  region: string;
  zone: string;
  clock: '24' | '12' | 'region';
  dates: 'region' | 'day-month' | 'month-day' | 'year-first';
  numbers: 'region' | 'point' | 'comma' | 'space';
  serverZone: string;
}
export const defaultRegion: Region = { region: '', zone: '', clock: '24', dates: 'region', numbers: 'region', serverZone: '' };

const KEY = 'nova.region', SEEN = 'nova.zone';
const read = (key: string) => {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
};
const write = (key: string, v: string) => {
  try {
    localStorage.setItem(key, v);
  } catch {
    // Without storage the next visit begins with the standard forms.
  }
};

export const zoneFits = (zone: string): boolean => {
  try {
    return !!new Intl.DateTimeFormat('en', { timeZone: zone });
  } catch {
    return false;
  }
};
const one = <V extends string>(v: unknown, of: readonly V[]): V => (of.includes(v as V) ? (v as V) : of[0]!);
/** Takes only what this browser can show: it may not know a zone that the server knows. */
export function readRegion(raw: unknown): Region {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  const zone = (v: unknown) => (typeof v === 'string' && v && zoneFits(v) ? v : '');
  return {
    region: typeof r['region'] === 'string' && /^[A-Z]{2}$/.test(r['region']) ? r['region'] : '', zone: zone(r['zone']), serverZone: zone(r['serverZone']),
    clock: one(r['clock'], ['24', '12', 'region']), dates: one(r['dates'], ['region', 'day-month', 'month-day', 'year-first']), numbers: one(r['numbers'], ['region', 'point', 'comma', 'space']),
  };
}
const parse = (s: string | null) => {
  try {
    return readRegion(JSON.parse(s ?? '{}'));
  } catch {
    return defaultRegion;
  }
};

/** From the last visit, so that the first times are already the right ones. */
export const region = store<Region>(parse(read(KEY)));
export function takeRegion(raw: unknown): boolean {
  const next = readRegion(raw);
  if (JSON.stringify(next) === JSON.stringify(region.get())) return false;
  region.set(next);
  write(KEY, JSON.stringify(next));
  return true;
}

// Browsers still say the former names of some places.
const renamed: Record<string, string> = {
  'Asia/Calcutta': 'Asia/Kolkata', 'Asia/Katmandu': 'Asia/Kathmandu', 'Asia/Rangoon': 'Asia/Yangon', 'Asia/Saigon': 'Asia/Ho_Chi_Minh', 'Europe/Kiev': 'Europe/Kyiv', 'America/Godthab': 'America/Nuuk',
  'Atlantic/Faeroe': 'Atlantic/Faroe', 'Pacific/Ponape': 'Pacific/Pohnpei', 'Pacific/Truk': 'Pacific/Chuuk', 'Pacific/Enderbury': 'Pacific/Kanton', 'America/Buenos_Aires': 'America/Argentina/Buenos_Aires', 'America/Indianapolis': 'America/Indiana/Indianapolis',
};
const present = (zone: string) => (renamed[zone] && zoneFits(renamed[zone]) ? renamed[zone] : zone);
export const deviceZone = (): string => present(new Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
/** The zone of this device that the person knows of. A new one is asked about and not followed silently. */
export const knownZone = store<string>((() => {
  const s = read(SEEN), here = deviceZone();
  if (s && zoneFits(s)) return present(s);
  write(SEEN, here);
  return here;
})());
export function knowZone(zone = deviceZone()): void {
  knownZone.set(zone);
  write(SEEN, zone);
}
/** The zone of all times on the screen. */
export const zoneNow = (): string => region.get().zone || knownZone.get();

const parts = (at: number, zone: string) => {
  const p = new Intl.DateTimeFormat('en', { timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' }).formatToParts(at);
  const n = (type: string) => Number(p.find((x) => x.type === type)!.value);
  return Date.UTC(n('year'), n('month') - 1, n('day'), n('hour'), n('minute'), n('second'));
};
/** "2026-05-04" and "18:30" on the person's clock as a moment; NaN if that is no date. */
export function momentOf(date: string, time: string, zone = zoneNow()): number {
  const wall = Date.parse(`${date}T${time}:00Z`);
  if (Number.isNaN(wall)) return NaN;
  // Twice, because the first guess may lie on the other side of a change of the clocks.
  let at = wall;
  for (let i = 0; i < 2; i++) at += wall - parts(at, zone);
  return at;
}
/** The day of a moment in the person's zone, as "2026-05-04". */
export const dayOf = (at: number, zone = zoneNow()): string => new Date(parts(at, zone)).toISOString().slice(0, 10);

// Codes that name no place in which somebody lives.
const noPlace = new Set(['EU', 'EZ', 'UN', 'QO', 'XA', 'XB', 'ZZ', 'CQ', 'AC', 'CP', 'DG', 'EA', 'IC', 'TA']);
export function regions(): { value: string; label: string }[] {
  const names = new Intl.DisplayNames('en', { type: 'region', fallback: 'none' });
  const out: { value: string; label: string }[] = [];
  const letters = [...'ABCDEFGHIJKLMNOPQRSTUVWXYZ'];
  for (const a of letters) for (const b of letters) {
    const code = a + b;
    const label = noPlace.has(code) ? undefined : names.of(code);
    // Former codes such as DD lead to the present one.
    if (label && Intl.getCanonicalLocales(`en-${code}`)[0] === `en-${code}`) out.push({ value: code, label });
  }
  return out.sort((x, y) => x.label.localeCompare(y.label));
}
export const zoneName = (zone: string): string => zone.replaceAll('_', ' ');
export const zones = (): { value: string; label: string }[] => [...new Set(['UTC', ...Intl.supportedValuesOf('timeZone').map(present).sort()])].map((value) => ({ value, label: zoneName(value) }));
