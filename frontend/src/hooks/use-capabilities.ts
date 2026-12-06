import { useQuery } from "@tanstack/react-query"
import { getCapabilities } from "@/lib/capabilities-repository"
import type { Capabilities } from "@/lib/capabilities-repository"
import { capabilityKeys } from "@/lib/query-keys"

const off: Capabilities = { llm: false }

// What the server offers. The answer rarely changes, so it is cached for
// long; while it loads and when it fails every optional feature counts as
// off, so a missing endpoint never shows a feature the server lacks.
export function useCapabilities(): Capabilities {
  const query = useQuery({
    queryKey: capabilityKeys.all,
    queryFn: getCapabilities,
    staleTime: 10 * 60 * 1000,
    retry: false,
  })
  return query.data ?? off
}
