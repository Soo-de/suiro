const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

const two = (n: number) => String(n).padStart(2, "0");

/** Local "hh:mm". */
export function formatClock(time: Date | number): string {
  const d = new Date(time);
  return `${two(d.getHours())}:${two(d.getMinutes())}`;
}

/** Local "yyyy-mm-dd hh:mm:ss"; an unparsable value comes back unchanged. */
export function formatFullTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${formatClock(d)}:${two(d.getSeconds())}`;
}

const dayNumber = (d: Date) => Math.round(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 86_400_000);

/**
 * Today and yesterday (local calendar days) read "today 09:14" / "yesterday 18:20"; other days "8 Dec", with
 * the year when it differs from now's. An unparsable value is returned unchanged.
 */
export function formatWhen(iso: string, now: Date): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const diff = dayNumber(now) - dayNumber(d);
  if (diff === 0) return `today ${formatClock(d)}`;
  if (diff === 1) return `yesterday ${formatClock(d)}`;
  const day = `${d.getDate()} ${MONTHS[d.getMonth()]}`;
  return d.getFullYear() === now.getFullYear() ? day : `${day} ${d.getFullYear()}`;
}

/** Like formatWhen for an epoch time, except that a time of today reads as the clock alone ("09:14"). */
export function formatSince(at: number, now: Date): string {
  const d = new Date(at);
  return dayNumber(d) === dayNumber(now) ? formatClock(d) : formatWhen(d.toISOString(), now);
}
