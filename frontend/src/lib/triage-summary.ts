import type { TriageDestination, TriageRow, TriageTarget } from "@/types/triage"

export interface Summary {
  copies: { label: string; count: number }[]
  archive: { folder: string; count: number }[]
  trash: number
  // Folders the selection uses that do not exist yet; they are created first.
  create: string[]
}

// summarize counts what applying the rows would do. Only rows with a change
// belong to an apply.
export function summarize(rows: TriageRow[], targets: TriageTarget[], trashFolder: string | null, destinations: TriageDestination[]): Summary {
  const copyCounts = new Map<string, number>()
  const archiveCounts = new Map<string, number>()
  let trash = 0
  const used = new Set<string>()
  for (const row of rows) {
    for (const key of row.copyTo) {
      const target = targets.find((t) => t.key === key)
      if (!target) continue
      copyCounts.set(key, (copyCounts.get(key) ?? 0) + 1)
      used.add(target.folder)
    }
    if (row.disposition === "archive") {
      archiveCounts.set(row.item.archiveFolder, (archiveCounts.get(row.item.archiveFolder) ?? 0) + 1)
      used.add(row.item.archiveFolder)
    } else if (row.disposition === "trash") {
      trash++
      if (trashFolder) used.add(trashFolder)
    }
  }
  return {
    copies: targets.filter((t) => copyCounts.has(t.key)).map((t) => ({ label: t.label, count: copyCounts.get(t.key) ?? 0 })),
    archive: [...archiveCounts].sort(([a], [b]) => a.localeCompare(b)).map(([folder, count]) => ({ folder, count })),
    trash,
    create: destinations.filter((d) => !d.exists && used.has(d.folder)).map((d) => d.folder),
  }
}
