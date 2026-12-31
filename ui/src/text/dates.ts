// Schedules are on the server's clock, so every time is shown on it too,
// whatever zone the browser is in.

let clockOf = formatter()

function formatter(timeZone?: string) {
  return new Intl.DateTimeFormat('en-GB', {
    timeZone,
    hourCycle: 'h23',
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: 'numeric',
    minute: 'numeric',
    second: 'numeric',
  })
}

export function setZone(zone?: string) {
  try {
    clockOf = formatter(zone)
  } catch {
    clockOf = formatter()
  }
}

type At = string | Date

// wall is a time as the server's clock shows it, to be read with the UTC getters.
function wall(at: At): Date {
  const p: Record<string, number> = {}
  for (const { type, value } of clockOf.formatToParts(new Date(at))) p[type] = Number(value)
  return new Date(Date.UTC(p.year!, p.month! - 1, p.day, p.hour, p.minute, p.second))
}

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
const MONTHS = 'January February March April May June July August September October November December'.split(' ')

const two = (n: number) => String(n).padStart(2, '0')
const dayName = (d: Date) => DAYS[d.getUTCDay()]!
const monthName = (d: Date) => MONTHS[d.getUTCMonth()]!
const hhmm = (d: Date) => `${two(d.getUTCHours())}:${two(d.getUTCMinutes())}`

// Calendar days from now to d: 0 today, -1 yesterday, 1 tomorrow.
const days = (d: Date, now: Date) => Math.floor(d.getTime() / 864e5) - Math.floor(now.getTime() / 864e5)

// The year is left out while the day and month can only mean one date.
const year = (d: Date, now: Date) => (Math.abs(days(d, now)) < 300 ? '' : ` ${d.getUTCFullYear()}`)

const short = (d: Date, now: Date) =>
  `${dayName(d).slice(0, 3)} ${d.getUTCDate()} ${monthName(d).slice(0, 3)}${year(d, now)}`

export const clock = (at: At) => hhmm(wall(at))

export function clockSeconds(at: At): string {
  const d = wall(at)
  return `${hhmm(d)}:${two(d.getUTCSeconds())}`
}

// isToday is by the server's day.
export const isToday = (at: At, now: At = new Date()) => days(wall(at), wall(now)) === 0

// weekday: "Sunday" within the last week, else "6 December".
export function weekday(at: At, now: At = new Date()): string {
  const [d, n] = [wall(at), wall(now)]
  return days(d, n) > -7 ? dayName(d) : dayMonth(at, now)
}

// dayMonth: "12 September".
export function dayMonth(at: At, now: At = new Date()): string {
  const d = wall(at)
  return `${d.getUTCDate()} ${monthName(d)}${year(d, wall(now))}`
}

// dayLong: "Sunday 3 January".
export const dayLong = (at: At, now: At = new Date()) => `${dayName(wall(at))} ${dayMonth(at, now)}`

// dayYear: "Tuesday 29 December 2026".
export function dayYear(at: At): string {
  const d = wall(at)
  return `${dayName(d)} ${d.getUTCDate()} ${monthName(d)} ${d.getUTCFullYear()}`
}

// fileDate: "28 Dec 2026".
export function fileDate(at: At): string {
  const d = wall(at)
  return `${d.getUTCDate()} ${monthName(d).slice(0, 3)} ${d.getUTCFullYear()}`
}

// dayAt: "Today at 03:39", "Sunday at 06:11", and for longer ago
// "Sunday 6 December".
export function dayAt(at: At, now: At = new Date()): string {
  const [d, n] = [wall(at), wall(now)]
  const ago = days(d, n)
  if (ago === 0) return `Today at ${hhmm(d)}`
  if (ago === -1) return `Yesterday at ${hhmm(d)}`
  if (ago < 0 && ago > -7) return `${dayName(d)} at ${hhmm(d)}`
  return dayLong(at, now)
}

// ranAt: "Today 03:00", "Mon 28 Dec 03:39".
export function ranAt(at: At, now: At = new Date()): string {
  const [d, n] = [wall(at), wall(now)]
  return `${days(d, n) === 0 ? 'Today' : short(d, n)} ${hhmm(d)}`
}

// nextDay is the day something runs: "Tonight", "Today", "Tomorrow", "Sun 3 Jan".
function nextDay(d: Date, now: Date): string {
  const away = days(d, now)
  const hour = d.getUTCHours()
  if ((away === 0 && hour >= 18) || (away === 1 && hour < 6)) return 'Tonight'
  if (away <= 0) return 'Today'
  return away === 1 ? 'Tomorrow' : short(d, now)
}

// runsAt: "Tonight 03:00", "Sun 3 Jan 05:00".
export function runsAt(at: At, now: At = new Date()): string {
  const d = wall(at)
  return `${nextDay(d, wall(now))} ${hhmm(d)}`
}

// runsAtText is the same within a sentence: "tonight at 03:00".
export function runsAtText(at: At, now: At = new Date()): string {
  const d = wall(at)
  return `${midSentence(nextDay(d, wall(now)))} at ${hhmm(d)}`
}

// dateOption: "Tue 29 Dec, 03:30".
export function dateOption(at: At, now: At = new Date()): string {
  const d = wall(at)
  return `${short(d, wall(now))}, ${hhmm(d)}`
}

// dateOnly: "Tue 29 Dec".
export const dateOnly = (at: At, now: At = new Date()) => short(wall(at), wall(now))

// midSentence takes the capital off "Today" and its like, and leaves days' names.
export const midSentence = (s: string) => s.replace(/^(Today|Tonight|Tomorrow|Yesterday)/, (w) => w.toLowerCase())
