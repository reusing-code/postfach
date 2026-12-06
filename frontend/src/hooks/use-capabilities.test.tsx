import { describe, expect, it } from "vitest"
import { renderHook, waitFor } from "@testing-library/react"
import { useCapabilities } from "@/hooks/use-capabilities"
import { apiError, mockApi } from "@/test/api-mock"
import { createTestQueryClient, queryWrapper } from "@/test/render"

describe("useCapabilities", () => {
  it("is off while loading and takes the server's answer", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    const { result } = renderHook(() => useCapabilities(), { wrapper: queryWrapper(createTestQueryClient()) })
    expect(result.current.llm).toBe(false)
    await waitFor(() => expect(result.current.llm).toBe(true))
  })

  it("stays off when the request fails", async () => {
    const api = mockApi({ "GET /capabilities": apiError(500, "boom") })
    const { result } = renderHook(() => useCapabilities(), { wrapper: queryWrapper(createTestQueryClient()) })
    await waitFor(() => expect(api.callsTo("GET", "/capabilities")).toHaveLength(1))
    expect(result.current.llm).toBe(false)
  })
})
