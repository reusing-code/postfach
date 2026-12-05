import { describe, expect, it } from "vitest"
import { render, screen } from "@testing-library/react"
import { HomePage } from "./index"

describe("HomePage", () => {
  it("shows the app title", () => {
    render(<HomePage />)
    expect(screen.getByRole("heading", { name: "Postfach" })).toBeInTheDocument()
  })
})
