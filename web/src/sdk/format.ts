import { locale, tr } from '@/i18n';
import { region, zoneNow, type Region } from './region.ts';

// The forms follow the person (SET-07). Building them is slow, so one set is kept for as long as nothing changes.
const signs = { point: 'en-US', comma: 'de-DE', space: 'fr-FR' } as const;
function build(r: Region, zone: string) {
  const base = r.region ? `${locale}-${r.region}` : locale;
  const numbers = r.numbers === 'region' ? base : signs[r.numbers];
  const dates = { region: base, 'day-month': 'en-GB', 'month-day': 'en-US', 'year-first': 'sv-SE' }[r.dates];
  const hours: Intl.DateTimeFormatOptions = r.clock === '24' ? { hourCycle: 'h23' } : r.clock === '12' ? { hour12: true } : {};
  const date = (where: string, o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(where, { timeZone: zone, ...o });
  const hour = r.clock === '24' ? '2-digit' : 'numeric';
  // Months are words, so that day and month cannot be confused; the year first needs no words, but always the year.
  const day = r.dates === 'year-first' ? date(dates, { dateStyle: 'short' }) : date(dates, { day: 'numeric', month: 'short', year: 'numeric' });
  const clockBase = r.clock === 'region' ? base : locale;
  const cache = new Map<string, Intl.NumberFormat>();
  const num = (digits: number) => {
    const k = String(digits);
    let f = cache.get(k);
    if (!f) cache.set(k, (f = new Intl.NumberFormat(numbers, { maximumFractionDigits: digits })));
    return f;
  };
  const full: Intl.DateTimeFormatOptions = { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' };
  return {
    num, day, dayShort: r.dates === 'year-first' ? day : date(dates, { day: 'numeric', month: 'short' }), year: date('en', { year: 'numeric' }),
    clock: date(clockBase, { hour, minute: '2-digit', ...hours }), clockSec: date(clockBase, { hour, minute: '2-digit', second: '2-digit', ...hours }),
    exact: (z: string) => {
      const d = new Intl.DateTimeFormat(r.dates === 'year-first' ? locale : dates, { ...full, timeZone: z }), c = new Intl.DateTimeFormat(clockBase, { hour, minute: '2-digit', second: '2-digit', timeZoneName: 'short', ...hours, timeZone: z });
      return (t: number) => `${d.format(t)} at ${c.format(t)}`;
    },
  };
}
let kept: { r: Region; zone: string; forms: ReturnType<typeof build> } | undefined;
function forms() {
  const r = region.get(), zone = zoneNow();
  if (kept?.r !== r || kept.zone !== zone) kept = { r, zone, forms: build(r, zone) };
  return kept.forms;
}
const num = (digits: number) => forms().num(digits);
/** Whether two zones show the same clock at a moment; their names may differ all the same. */
const sameClock = (a: string, b: string, t: number) => a === b || dayClock(a, t) === dayClock(b, t);
const dayClock = (timeZone: string, t: number) => new Intl.DateTimeFormat('en', { timeZone, dateStyle: 'short', timeStyle: 'short' }).format(t);

const rel = new Intl.RelativeTimeFormat(locale, { numeric: 'always' });
const listing = new Intl.ListFormat(locale, { type: 'conjunction' });
type When = string | number | Date;
const ms = (t: When) => (typeof t === 'number' ? t : new Date(t).getTime());
const none = '–';

function scaled(value: number, base: number, units: string[]) {
  let v = Math.abs(value);
  let i = 0;
  while (i < units.length - 1 && v >= base * 0.9995) {
    v /= base;
    i++;
  }
  const text = i === 0 || v >= 99.95 ? num(0).format(v) : num(1).format(v);
  return `${value < 0 ? '−' : ''}${text} ${units[i]}`;
}

/** Numbers, sizes and times in the words of people. Invalid values become a dash. */
export const format = {
  number: (v: number, digits = 0) => (Number.isFinite(v) ? num(digits).format(v) : none),
  /** 2.4 GB, in steps of 1000. With `binary` 2.2 GiB, for memory. */
  bytes: (v: number, o: { binary?: boolean } = {}) =>
    Number.isFinite(v) ? (o.binary ? scaled(v, 1024, ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']) : scaled(v, 1000, ['B', 'KB', 'MB', 'GB', 'TB', 'PB'])) : none,
  exactBytes: (v: number) => tr('core', 'format.exactBytes', { value: num(0).format(v) }),
  rate: (perSecond: number) => (Number.isFinite(perSecond) ? `${format.bytes(perSecond)}/s` : none),
  /** From a share: 0.42 becomes 42 %. */
  percent: (share: number, digits = 0) => (Number.isFinite(share) ? `${num(digits).format(share * 100)}\u202f%` : none),
  /** 850 ms, 12 s, 3 min 20 s, 2 h 5 min, 4 days 3 h. */
  duration(millis: number) {
    if (!Number.isFinite(millis)) return none;
    if (millis < 1000) return `${Math.round(millis)} ms`;
    const s = Math.round(millis / 1000);
    if (s < 60) return `${s} s`;
    const two = (a: number, au: string, b: number, bu: string) => (b ? `${a} ${au} ${b} ${bu}` : `${a} ${au}`);
    if (s < 3600) return two(Math.floor(s / 60), 'min', s % 60, 's');
    if (s < 86_400) return two(Math.floor(s / 3600), 'h', Math.floor((s % 3600) / 60), 'min');
    const h = Math.floor((s % 86_400) / 3600);
    return tr('core', 'format.days', { count: Math.floor(s / 86_400), hours: h });
  },
  /** 3 minutes ago, in 2 hours, 4 May. */
  ago(t: When, now = Date.now()) {
    const d = ms(t) - now;
    if (Number.isNaN(d)) return none;
    const a = Math.abs(d);
    if (a < 45_000) return tr('core', d > 5000 ? 'format.soon' : 'format.justNow');
    if (a < 3600_000) return rel.format(Math.round(d / 60_000), 'minute');
    if (a < 22 * 3600_000) return rel.format(Math.round(d / 3600_000), 'hour');
    if (a < 14 * 86_400_000) return rel.format(Math.round(d / 86_400_000) || Math.sign(d), 'day');
    return format.date(t, now);
  },
  /** Without the year if it is the present one. */
  date: (t: When, now = Date.now()) => (Number.isNaN(ms(t)) ? none : (forms().year.format(ms(t)) === forms().year.format(now) ? forms().dayShort : forms().day).format(ms(t))),
  time: (t: When, seconds = false) => (Number.isNaN(ms(t)) ? none : (seconds ? forms().clockSec : forms().clock).format(ms(t))),
  dateTime: (t: When) => (Number.isNaN(ms(t)) ? none : `${format.date(t)}, ${format.time(t)}`),
  /** Everything, with the zone, and the time of the server where it differs; for the text that appears on pointing. */
  exact(t: When) {
    const at = ms(t), zone = zoneNow(), { serverZone } = region.get();
    if (Number.isNaN(at)) return none;
    const mine = forms().exact(zone)(at);
    return !serverZone || sameClock(zone, serverZone, at) ? mine : `${mine}\n${tr('core', 'format.serverTime', { time: forms().exact(serverZone)(at) })}`;
  },
  /** The sign before the broken part of a number. */
  point: () => num(1).formatToParts(1.5).find((p) => p.type === 'decimal')?.value ?? '.',
  list: (items: string[]) => listing.format(items),
};
