/** A size in bytes as people read it, in powers of 1000, as disks are sold:
 *  "850 MB", "8.1 GB", "125 GB", "1.8 TB". Mirrors telegram.Size in the Go
 *  code. */
export function formatSize(bytes: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let v = bytes
  let i = 0
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000
    i++
  }
  return `${i === 0 || v >= 10 ? Math.round(v) : v.toFixed(1)} ${units[i]}`
}

const sameYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const otherYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
const timeOfDay = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })

/** "18 Nov", or "18 Nov 2025" when not this year. */
export function formatDate(iso: string): string {
  const date = new Date(iso)
  return (date.getFullYear() === new Date().getFullYear() ? sameYear : otherYear).format(date)
}

/** "today at 09:00", "yesterday at 21:00", "tomorrow at 09:00" or
 *  "18 Nov at 09:00". */
export function formatWhen(iso: string): string {
  const date = new Date(iso)
  const days = Math.round((startOfDay(date) - startOfDay(new Date())) / 86_400_000)
  const day = days === 0 ? 'today' : days === -1 ? 'yesterday' : days === 1 ? 'tomorrow' : formatDate(iso)
  return `${day} at ${timeOfDay.format(date)}`
}

/** Whole days since iso. */
export function daysSince(iso: string): number {
  return Math.floor((Date.now() - new Date(iso).getTime()) / 86_400_000)
}

/** "today", "yesterday", "12 days ago", "3 months ago" or "2 years ago". */
export function formatAgo(iso: string): string {
  const days = daysSince(iso)
  if (days <= 0) return 'today'
  if (days === 1) return 'yesterday'
  if (days < 60) return `${days} days ago`
  if (days < 730) return `${Math.round(days / 30.4)} months ago`
  return `${Math.floor(days / 365)} years ago`
}

function startOfDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
}

export function plural(count: number, word: string, pluralWord = `${word}s`): string {
  return `${count.toLocaleString('en')} ${count === 1 ? word : pluralWord}`
}

/** "Dune (2021)", or "Ted Lasso · Season 3", as the Go code names items. */
export function itemName(s: { kind: string; title: string; year: number; season: number }): string {
  if (s.kind === 'season') return `${s.title} · Season ${s.season}`
  return s.year > 0 ? `${s.title} (${s.year})` : s.title
}
