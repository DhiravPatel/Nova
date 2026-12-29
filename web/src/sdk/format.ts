import { locale, tr } from '@/i18n';

const num = (digits: number, min = 0) => new Intl.NumberFormat(locale, { maximumFractionDigits: digits, minimumFractionDigits: min });
const n0 = num(0);
const n1 = num(1);
const date = (o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(locale, o);
const day = date({ day: 'numeric', month: 'short', year: 'numeric' });
const dayShort = date({ day: 'numeric', month: 'short' });
const clock = date({ hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
const clockSec = date({ hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
const exact = date({ dateStyle: 'full', timeStyle: 'long' });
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
  const text = i === 0 || v >= 99.95 ? n0.format(v) : n1.format(v);
  return `${value < 0 ? '−' : ''}${text} ${units[i]}`;
}

/** Numbers, sizes and times in the words of people. Invalid values become a dash. */
export const format = {
  number: (v: number, digits = 0) => (Number.isFinite(v) ? num(digits).format(v) : none),
  /** 2.4 GB, in steps of 1000. With `binary` 2.2 GiB, for memory. */
  bytes: (v: number, o: { binary?: boolean } = {}) =>
    Number.isFinite(v) ? (o.binary ? scaled(v, 1024, ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']) : scaled(v, 1000, ['B', 'KB', 'MB', 'GB', 'TB', 'PB'])) : none,
  exactBytes: (v: number) => tr('core', 'format.exactBytes', { value: n0.format(v) }),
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
  date: (t: When, now = Date.now()) => (Number.isNaN(ms(t)) ? none : (new Date(ms(t)).getFullYear() === new Date(now).getFullYear() ? dayShort : day).format(ms(t))),
  time: (t: When, seconds = false) => (Number.isNaN(ms(t)) ? none : (seconds ? clockSec : clock).format(ms(t))),
  dateTime: (t: When) => (Number.isNaN(ms(t)) ? none : `${format.date(t)}, ${format.time(t)}`),
  /** Everything, with the zone; for the text that appears on pointing. */
  exact: (t: When) => (Number.isNaN(ms(t)) ? none : exact.format(ms(t))),
  list: (items: string[]) => listing.format(items),
};
