import i18n from "@/i18n"

export function formatDateTime(iso: string): string {
  return new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium", timeStyle: "short" }).format(new Date(iso))
}

const units = ["B", "KB", "MB", "GB", "TB"]

export function formatBytes(bytes: number): string {
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  const digits = unit === 0 || value >= 100 ? 0 : 1
  return `${new Intl.NumberFormat(i18n.language, { maximumFractionDigits: digits }).format(value)} ${units[unit]}`
}

export function formatDate(iso: string): string {
  return new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium" }).format(new Date(iso))
}

// formatShortDate is the compact date of a result row: the time for today,
// day and month this year, the full date otherwise.
export function formatShortDate(iso: string, now = new Date()): string {
  const d = new Date(iso)
  if (d.toDateString() === now.toDateString()) {
    return new Intl.DateTimeFormat(i18n.language, { timeStyle: "short" }).format(d)
  }
  if (d.getFullYear() === now.getFullYear()) {
    return new Intl.DateTimeFormat(i18n.language, { day: "numeric", month: "short" }).format(d)
  }
  return new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium" }).format(d)
}
