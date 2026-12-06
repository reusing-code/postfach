import { useMutation } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { errorMessage } from "@/lib/error-codes"
import { startExport } from "@/lib/export-repository"

// useExport starts the download of the whole archive, or of one mailbox
// when called with its ID.
export function useExport() {
  const { t } = useTranslation()
  return useMutation({
    mutationFn: (accountId?: string) => startExport(accountId),
    onSuccess: () => toast.success(t("export.started")),
    meta: { errorMessage },
  })
}
