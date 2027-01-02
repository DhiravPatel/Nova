import { afterEach, expect, it } from 'vitest';
import { format } from './format.ts';
import { dayOf, defaultRegion, knownZone, knowZone, momentOf, readRegion, region, regions, takeRegion, zoneNow, zones } from './region.ts';

const at = Date.parse('2026-05-04T16:30:05Z');
const as = (r: object) => void takeRegion({ zone: 'Europe/Berlin', ...r });
afterEach(() => { takeRegion(defaultRegion); localStorage.clear(); });

it('SET-07-T01 shows times in the zone of the person and the one of the server on pointing', () => {
  as({ serverZone: 'Asia/Kolkata' });
  expect(format.time(at)).toBe('18:30');
  expect(format.exact(at)).toContain('18:30:05');
  expect(format.exact(at).split('\n')[1]).toMatch(/^On the server: .*22:00:05/);
  as({ serverZone: 'Europe/Paris' });
  expect(format.exact(at)).not.toContain('server'); // the same clock needs no second line
});

it('SET-07 forms follow the region or the own choice', () => {
  const later = Date.parse('2027-01-01T00:00:00Z');
  expect([format.number(1234567.5, 1), format.date(at, later)]).toEqual(['1,234,567.5', 'May 4, 2026']);
  as({ region: 'IN' });
  expect(format.number(1234567.5, 1)).toBe('12,34,567.5');
  as({ region: 'DE' });
  expect(format.number(1234567.5, 1)).toBe('1.234.567,5');
  as({ region: 'DE', numbers: 'point', dates: 'month-day', clock: '12' });
  expect([format.number(1234.5, 1), format.date(at, later), format.time(at)]).toEqual(['1,234.5', 'May 4, 2026', expect.stringMatching(/^6:30\sPM$/)]);
  as({ dates: 'day-month' });
  expect(format.date(at, later)).toBe('4 May 2026');
  as({ dates: 'year-first' });
  expect([format.date(at, at), format.date(at, later)]).toEqual(['2026-05-04', '2026-05-04']); // never without the year
  as({ numbers: 'comma' });
  expect([format.point(), format.bytes(2_400_000_000)]).toEqual([',', '2,4 GB']);
});

it('SET-07-T05 leaves out what this browser cannot show', () => {
  expect(readRegion({ region: 'de', zone: 'Mars/Crater', clock: 7, dates: 'x', numbers: null, serverZone: 3 })).toEqual(defaultRegion);
  expect(readRegion(null)).toEqual(defaultRegion);
});

it('SET-07-T04 a new zone of the device is not followed silently', () => {
  takeRegion(defaultRegion);
  knowZone('Asia/Tokyo');
  expect(zoneNow()).toBe('Asia/Tokyo');
  expect(knownZone.get()).toBe('Asia/Tokyo');
  as({});
  expect(zoneNow()).toBe('Europe/Berlin');
  expect(region.get().zone).toBe('Europe/Berlin');
});

it('reads a day and an hour on the clock of the person, also at a change of the clocks', () => {
  expect(new Date(momentOf('2026-05-04', '18:30', 'Europe/Berlin')).toISOString()).toBe('2026-05-04T16:30:00.000Z');
  expect(new Date(momentOf('2026-03-29', '03:30', 'Europe/Berlin')).toISOString()).toBe('2026-03-29T01:30:00.000Z');
  expect(new Date(momentOf('2026-10-25', '12:00', 'Europe/Berlin')).toISOString()).toBe('2026-10-25T11:00:00.000Z');
  expect(momentOf('soon', '12:00')).toBeNaN();
  expect(dayOf(Date.parse('2026-05-04T23:30:00Z'), 'Europe/Berlin')).toBe('2026-05-05');
});

it('offers real places and zones only', () => {
  const r = regions();
  expect(r.find((x) => x.value === 'IN')?.label).toBe('India');
  expect(r.some((x) => ['DD', 'EU', 'ZZ', 'SU'].includes(x.value))).toBe(false);
  expect(r.length).toBeGreaterThan(230);
  const names = zones().map((z) => z.value);
  expect(names).toEqual(expect.arrayContaining(['UTC', 'Asia/Kolkata', 'Europe/Kyiv']));
  expect(names).not.toContain('Asia/Calcutta');
});
