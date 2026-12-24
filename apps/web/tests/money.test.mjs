import assert from 'node:assert/strict';
import test from 'node:test';
import { currencyDigits, formatAmountInput, formatMoney, inputToMinor, isSupportedCurrency, minorToInput } from '../app/money.ts';

test('supported display currencies match the API contract', () => {
  for (const currency of ['IDR', 'USD', 'SGD', 'AUD']) assert.equal(isSupportedCurrency(currency), true);
  assert.equal(isSupportedCurrency('EUR'), false);
});

test('minor units convert exactly for zero-decimal and fractional currencies', () => {
  assert.equal(currencyDigits('IDR'), 0);
  assert.equal(minorToInput('1250', 'IDR'), '1250');
  assert.equal(inputToMinor('1,250', 'IDR'), 1250);
  for (const currency of ['USD', 'SGD', 'AUD']) {
    assert.equal(currencyDigits(currency), 2);
    assert.equal(minorToInput('12345', currency), '123.45');
    assert.equal(inputToMinor('123.45', currency), 12345);
  }
});

test('amount input rejects excess fractional precision and unsafe minor-unit values', () => {
  assert.ok(Number.isNaN(inputToMinor('12.345', 'USD')));
  assert.ok(Number.isNaN(inputToMinor('1.5', 'IDR')));
  assert.ok(Number.isNaN(inputToMinor('90071992547409.92', 'USD')));
  assert.equal(minorToInput('9007199254740992', 'USD'), '');
});

test('display formatting preserves fractional amounts and currency labels', () => {
  assert.equal(formatMoney(12345, 'USD'), '$123.45');
  assert.equal(formatMoney(12000, 'SGD'), 'SGD\u00a0120');
  assert.equal(formatMoney(120000, 'IDR'), 'Rp 120,000');
  assert.equal(formatAmountInput('1234.50'), '1,234.50');
});
