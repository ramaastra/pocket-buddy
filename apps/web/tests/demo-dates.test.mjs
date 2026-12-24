import assert from 'node:assert/strict';
import test from 'node:test';
import { localCalendarDateOffset } from '../app/demo-dates.ts';

test('demo dates follow local calendar days across month and year boundaries', () => {
  assert.equal(localCalendarDateOffset(1, new Date(2026, 11, 31, 23, 30)), '2027-01-01');
  assert.equal(localCalendarDateOffset(-1, new Date(2027, 0, 1, 0, 30)), '2026-12-31');
  assert.equal(localCalendarDateOffset(1, new Date(2026, 1, 28)), '2026-03-01');
});

test('demo date helper rejects fractional day offsets', () => {
  assert.throws(() => localCalendarDateOffset(1.5), RangeError);
});
