import { put } from "@/lib/api"

// The change ends every session; the response carries the token of the new one.
export function changePassword(currentPassword: string, newPassword: string): Promise<{ token: string }> {
  return put<{ token: string }>("/settings/password", { currentPassword, newPassword })
}
