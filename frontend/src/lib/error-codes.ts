import i18n from "@/i18n"
import { ApiError } from "@/lib/api"

// errorMessage turns an error into a user-facing text: the translation of
// the endpoint's fixed code (errors.<code>) when there is one, otherwise the
// server's message. The server's message is passed as {{detail}}, which
// invalid_input uses because it names the field.
export function errorMessage(error: unknown): string {
  if (error instanceof ApiError && error.code) {
    const key = `errors.${error.code}`
    if (i18n.exists(key)) return i18n.t(key, { detail: error.message })
  }
  if (error instanceof Error && error.message) return error.message
  return i18n.t("common.error")
}
