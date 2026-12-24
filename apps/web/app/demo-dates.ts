export function localCalendarDateOffset(daysFromToday: number, now = new Date()): string {
  if (!Number.isInteger(daysFromToday)) throw new RangeError('daysFromToday must be an integer');
  const date = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  date.setDate(date.getDate() + daysFromToday);
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${year}-${month}-${day}`;
}
