import { get } from "@/lib/api"

export interface Capabilities {
  llm: boolean
}

export function getCapabilities(): Promise<Capabilities> {
  return get<Capabilities>("/capabilities")
}
