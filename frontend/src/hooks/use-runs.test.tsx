import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act, renderHook, screen } from "@testing-library/react"
import { Toaster } from "sonner"
import { QueryClientProvider } from "@tanstack/react-query"
import type { ReactNode } from "react"
import { RUN_POLL_MS, useRun, useRunFinishedToast } from "@/hooks/use-runs"
import { mockApi } from "@/test/api-mock"
import { createTestQueryClient } from "@/test/render"
import type { Account } from "@/types/account"
import type { Run } from "@/types/run"

const run: Run = {
  id: "run-1",
  accountId: "acc-1",
  trigger: "manual",
  state: "running",
  errorCode: "",
  currentFolder: "archive",
  startedAt: "2026-01-01T10:00:00Z",
  finishedAt: null,
  seen: 10,
  fetched: 3,
  stored: 3,
  duplicates: 0,
  skipped: 0,
  failed: 0,
  bytes: 1000,
}

function wrapper({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={createTestQueryClient()}>
      {children}
      <Toaster />
    </QueryClientProvider>
  )
}

describe("useRun", () => {
  beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }))
  afterEach(() => vi.useRealTimers())

  it("polls every 2 s while the run is running and stops after", async () => {
    let state: Run["state"] = "running"
    const api = mockApi({ "GET /runs/run-1": () => ({ ...run, state }) })
    const { result } = renderHook(() => useRun("run-1"), { wrapper })

    await vi.waitFor(() => expect(result.current.data?.state).toBe("running"))
    expect(api.callsTo("GET", "/runs/run-1")).toHaveLength(1)

    await act(() => vi.advanceTimersByTimeAsync(RUN_POLL_MS))
    expect(api.callsTo("GET", "/runs/run-1")).toHaveLength(2)

    state = "succeeded"
    await act(() => vi.advanceTimersByTimeAsync(RUN_POLL_MS))
    await vi.waitFor(() => expect(result.current.data?.state).toBe("succeeded"))
    const calls = api.callsTo("GET", "/runs/run-1").length

    await act(() => vi.advanceTimersByTimeAsync(RUN_POLL_MS * 3))
    expect(api.callsTo("GET", "/runs/run-1")).toHaveLength(calls)
  })
})

function account(backup: Account["backup"], lastRun: Run | null): Account {
  return {
    id: "acc-1",
    kind: "imap",
    name: "Private",
    enabled: true,
    host: "imap.example.com",
    port: 993,
    security: "tls",
    username: "u",
    hasPassword: true,
    folders: [],
    createdAt: "",
    updatedAt: "",
    backup,
    lastRun,
  }
}

describe("useRunFinishedToast", () => {
  it("toasts when a backup ends, also one that was running before the page loaded", async () => {
    mockApi({})
    const { rerender } = renderHook(({ accounts }) => useRunFinishedToast(accounts), {
      wrapper,
      initialProps: { accounts: [account({ state: "running", runId: "run-1" }, null)] },
    })
    expect(screen.queryByText(/Backup of Private/)).not.toBeInTheDocument()

    rerender({ accounts: [account({ state: "idle" }, { ...run, state: "succeeded", stored: 7, duplicates: 2 })] })
    expect(await screen.findByText("Backup of Private done: 7 new, 2 duplicates.")).toBeInTheDocument()
  })

  it("does not toast for an account that was idle all along", async () => {
    mockApi({})
    const { rerender } = renderHook(({ accounts }) => useRunFinishedToast(accounts), {
      wrapper,
      initialProps: { accounts: [account({ state: "idle" }, { ...run, state: "failed" })] },
    })
    rerender({ accounts: [account({ state: "idle" }, { ...run, state: "failed" })] })
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByText(/Backup of Private/)).not.toBeInTheDocument()
  })
})
