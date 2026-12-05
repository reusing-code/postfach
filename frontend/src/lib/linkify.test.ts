import { describe, expect, it } from "vitest"
import { linkify } from "@/lib/linkify"

describe("linkify", () => {
  it("links http(s) URLs and leaves the rest as text", () => {
    expect(linkify("see https://example.com/a?b=1. and http://x.org/y)")).toEqual([
      { type: "text", text: "see " },
      { type: "link", text: "https://example.com/a?b=1", href: "https://example.com/a?b=1" },
      { type: "text", text: ". and " },
      { type: "link", text: "http://x.org/y", href: "http://x.org/y" },
      { type: "text", text: ")" },
    ])
  })

  it("never links other schemes", () => {
    expect(linkify("javascript:alert(1) data:text/html,x ftp://a mailto:a@b")).toEqual([
      { type: "text", text: "javascript:alert(1) data:text/html,x ftp://a mailto:a@b" },
    ])
  })

  it("handles text without links and bare schemes", () => {
    expect(linkify("")).toEqual([])
    expect(linkify("https:// nothing")).toEqual([{ type: "text", text: "https:// nothing" }])
  })
})
