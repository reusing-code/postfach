import { describe, expect, it } from "vitest"
import { screen } from "@testing-library/react"
import { AccountRunsPage } from "@/routes/account-runs"
import { mockApi } from "@/test/api-mock"
import { renderWithRouter } from "@/test/render"
import type { Run } from "@/types/run"

const base: Run = {
  id: "run-1",
  accountId: "acc-1",
  trigger: "schedule",
  state: "partial",
  errorCode: "folder_missing",
  currentFolder: "",
  startedAt: "2026-01-01T10:00:00Z",
  finishedAt: "2026-01-01T10:05:00Z",
  seen: 12,
  fetched: 10,
  stored: 9,
  duplicates: 1,
  skipped: 1,
  failed: 1,
  bytes: 2048,
}

describe("AccountRunsPage", () => {
  it("lists runs with counters and shows folders and issues on demand", async () => {
    mockApi({
      "GET /accounts/acc-1": { id: "acc-1", name: "Private" },
      "GET /accounts/acc-1/runs": { items: [base] },
      "GET /runs/run-1": {
        ...base,
        folders: [
          { folder: "archive/2025", state: "done", errorCode: "", seen: 12, fetched: 10, stored: 9, duplicates: 1, skipped: 1, failed: 1 },
          { folder: "gone", state: "missing", errorCode: "folder_missing", seen: 0, fetched: 0, stored: 0, duplicates: 0, skipped: 0, failed: 0 },
        ],
        issues: [
          { folder: "archive/2025", uid: 7, code: "too_large" },
          { folder: "archive/2025", uid: 9, code: "fetch_refused" },
        ],
      },
    })
    const { user } = renderWithRouter(<AccountRunsPage accountId="acc-1" />)

    expect(await screen.findByRole("heading", { name: "Backups of Private" })).toBeInTheDocument()
    expect(screen.getByText("Partly done")).toBeInTheDocument()
    expect(screen.getByText("scheduled")).toBeInTheDocument()
    expect(screen.getByText("The folder does not exist (any more).")).toBeInTheDocument()
    expect(screen.getByText("2 KB")).toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "Folders and issues" }))
    expect(await screen.findByText("archive/2025")).toBeInTheDocument()
    expect(screen.getByText("missing")).toBeInTheDocument()
    expect(screen.getByText("archive/2025, UID 7: larger than MAX_MESSAGE_SIZE")).toBeInTheDocument()
    expect(screen.getByText("archive/2025, UID 9: the server refused or failed to deliver it")).toBeInTheDocument()
  })

  it("shows an empty history", async () => {
    mockApi({ "GET /accounts/acc-1": { id: "acc-1", name: "Private" }, "GET /accounts/acc-1/runs": { items: [] } })
    renderWithRouter(<AccountRunsPage accountId="acc-1" />)
    expect(await screen.findByText("No backups yet.")).toBeInTheDocument()
  })
})
