import { useMutation } from "@tanstack/react-query"
import { setToken } from "@/lib/api"
import { changePassword } from "@/lib/settings-repository"

export function useChangePassword() {
  return useMutation({
    mutationFn: ({ currentPassword, newPassword }: { currentPassword: string; newPassword: string }) =>
      changePassword(currentPassword, newPassword),
    onSuccess: ({ token }) => setToken(token),
    // The settings card shows the error inline.
    meta: { errorToast: false },
  })
}
