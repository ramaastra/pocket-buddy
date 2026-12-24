export const displayCurrencies = ['IDR', 'USD', 'SGD', 'AUD'] as const;
export type DisplayCurrency = typeof displayCurrencies[number];

export function isSupportedCurrency(value: string): value is DisplayCurrency {
  return displayCurrencies.includes(value as DisplayCurrency);
}

export function currencyDigits(currency: string): number {
  return new Intl.NumberFormat('en-US', { style: 'currency', currency }).resolvedOptions().maximumFractionDigits ?? 0;
}

export function minorToInput(value: string, currency: string): string {
  if (!value || !Number.isSafeInteger(Number(value))) return '';
  const digits = currencyDigits(currency);
  const scale = 10 ** digits;
  const amount = BigInt(value);
  const whole = amount / BigInt(scale);
  const fraction = (amount % BigInt(scale)).toString().padStart(digits, '0').replace(/0+$/, '');
  return `${whole}${fraction ? `.${fraction}` : ''}`;
}

export function inputToMinor(value: string, currency: string): number {
  const digits = currencyDigits(currency);
  const match = value.replace(/,/g, '').trim().match(/^(\d+)(?:\.(\d*))?$/);
  if (!match || (match[2] ?? '').length > digits) return NaN;
  const scale = BigInt(10) ** BigInt(digits);
  const fraction = (match[2] ?? '').padEnd(digits, '0');
  const minor = BigInt(match[1]) * scale + BigInt(fraction || '0');
  return minor <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(minor) : NaN;
}

export function formatAmountInput(value: string): string {
  const [whole = '', fraction] = value.replace(/[^\d.]/g, '').split('.', 2);
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  return fraction === undefined ? grouped : `${grouped}.${fraction}`;
}

export function currencySymbol(currency: string): string {
  if (currency === 'IDR') return 'Rp';
  return new Intl.NumberFormat('en-US', { style: 'currency', currency }).formatToParts(0).find((part) => part.type === 'currency')?.value ?? currency;
}

export function formatMoney(amount: number, currency: string): string {
  const digits = currencyDigits(currency);
  const hasFraction = digits > 0 && Math.abs(amount) % (10 ** digits) !== 0;
  return new Intl.NumberFormat('en-US', {
    style: 'currency', currency,
    minimumFractionDigits: hasFraction ? digits : 0,
    maximumFractionDigits: digits,
  }).format(amount / (10 ** digits)).replace('IDR', 'Rp');
}
