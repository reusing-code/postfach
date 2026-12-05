import { describe, expect, it } from "vitest"
import { parseSearch, searchQuery } from "@/lib/search-params"

describe("parseSearch", () => {
  it("keeps valid values and drops the rest", () => {
    expect(
      parseSearch({ q: "rechnung", accountId: "a1", dateFrom: "2025-01-01", dateTo: "soon", attachments: "1", page: "3", sortDate: "no", x: 1 }),
    ).toEqual({ q: "rechnung", accountId: "a1", dateFrom: "2025-01-01", attachments: true, page: 3 })
    expect(parseSearch({ q: "  ", page: "1" })).toEqual({})
  })
})

describe("searchQuery", () => {
  it("maps the state to the API parameters", () => {
    expect(searchQuery({ q: "a b", attachments: true, sortDate: true, page: 2 })).toBe("q=a+b&hasAttachments=true&sort=date&page=2&pageSize=50")
    expect(searchQuery({})).toBe("page=1&pageSize=50")
  })
})
