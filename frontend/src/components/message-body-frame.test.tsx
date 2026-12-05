import { describe, expect, it } from "vitest"
import { render, screen } from "@testing-library/react"
import { MessageBodyFrame } from "@/components/message-body-frame"
import { frameCSP } from "@/lib/message-frame"

describe("MessageBodyFrame", () => {
  it("sandboxes the frame without scripts or same origin", () => {
    render(<MessageBodyFrame html="<p>Hello</p>" remote={false} />)
    const frame = screen.getByTitle("Message content")
    expect(frame.getAttribute("sandbox")).toBe("allow-popups allow-popups-to-escape-sandbox")
    expect(frame.getAttribute("sandbox")).not.toMatch(/allow-scripts|allow-same-origin|allow-forms|allow-top-navigation/)
    expect(frame).toHaveAttribute("referrerpolicy", "no-referrer")
    const doc = frame.getAttribute("srcdoc") ?? ""
    expect(doc).toContain(`<meta http-equiv="Content-Security-Policy" content="${frameCSP(false)}">`)
    expect(doc).toContain('<base target="_blank">')
    expect(doc).toContain("<p>Hello</p>")
  })

  it("allows https images only after the opt-in", () => {
    expect(frameCSP(false)).toContain("img-src data:;")
    expect(frameCSP(false)).not.toContain("https:")
    expect(frameCSP(true)).toContain("img-src data: https:;")
    for (const csp of [frameCSP(false), frameCSP(true)]) {
      expect(csp).toContain("default-src 'none'")
      expect(csp).not.toContain("script-src")
      expect(csp).toContain("form-action 'none'")
      expect(csp).toContain("base-uri 'none'")
    }
  })
})
