import { describe, expect, it } from "vitest"
import i18n from "@/i18n"
import { ApiError } from "@/lib/api"
import { errorMessage } from "@/lib/error-codes"

describe("errorMessage", () => {
  it("translates a known code", () => {
    expect(errorMessage(new ApiError(401, "invalid credentials", "invalid_credentials"))).toBe("Wrong email or password.")
  })

  it("falls back to the server message for an unknown code", () => {
    expect(errorMessage(new ApiError(400, "something new", "some_new_code"))).toBe("something new")
  })

  it("translates invalid_input and conflict, keeping the field detail", async () => {
    expect(errorMessage(new ApiError(400, "password must be at least 8 characters", "invalid_input"))).toBe(
      "Please check your input: password must be at least 8 characters",
    )
    expect(errorMessage(new ApiError(409, "conflict", "conflict"))).toMatch(/conflicts with the current state/)
    await i18n.changeLanguage("de")
    try {
      expect(errorMessage(new ApiError(400, "name is required", "invalid_input"))).toBe("Bitte prüfe deine Eingabe: name is required")
    } finally {
      await i18n.changeLanguage("en")
    }
  })

  it("falls back to a generic text", () => {
    expect(errorMessage(new Error(""))).toBe("Something went wrong.")
    expect(errorMessage("nope")).toBe("Something went wrong.")
  })
})
