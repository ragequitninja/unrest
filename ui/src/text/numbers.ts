export const num = (n: number) => Math.round(n).toLocaleString('en-GB')

export const plural = (n: number, one: string, many = `${one}s`) => `${num(n)} ${n === 1 ? one : many}`

export function list(items: string[]): string {
  if (items.length < 2) return items.join('')
  return `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`
}

export const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

// freeName numbers a name that is taken: "USB disk 2".
export function freeName(name: string, taken: string[]): string {
  let out = name
  for (let i = 2; taken.some((t) => t.toLowerCase() === out.toLowerCase()); i++) out = `${name} ${i}`
  return out
}

// size writes bytes as disks are sold, in steps of 1000. The thresholds are on
// the rounded figure, so 9.96 GB reads 10 GB.
export function size(bytes: number): string {
  if (!bytes) return '0 KB'
  const gb = bytes / 1e9
  if (gb >= 999.5) return `${(gb / 1000).toFixed(gb >= 9999.5 ? 1 : 2)} TB`
  if (gb >= 9.95) return `${Math.round(gb)} GB`
  if (gb >= 0.9995) return `${gb.toFixed(1)} GB`
  const mb = bytes / 1e6
  if (mb >= 9.95) return `${Math.round(mb)} MB`
  if (mb >= 0.9995) return `${mb.toFixed(1)} MB`
  return `${Math.max(1, Math.round(bytes / 1e3))} KB`
}

// took: "8 s", "14 min", "1 h 12 min".
export function took(seconds: number): string {
  if (seconds < 59.5) return `${Math.max(1, Math.round(seconds))} s`
  const m = Math.round(seconds / 60)
  if (m < 60) return `${m} min`
  return m % 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${m / 60} h`
}

export function timeLeft(seconds: number): string {
  const m = seconds / 60
  if (m < 1.5) return 'About a minute left'
  if (m < 60) return `About ${Math.round(m)} minutes left`
  if (m < 90) return 'About an hour left'
  if (m < 48 * 60) return `About ${Math.round(m / 60)} hours left`
  return `About ${Math.round(m / 1440)} days left`
}
