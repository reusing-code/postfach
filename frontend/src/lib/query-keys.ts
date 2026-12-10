// Every key starts with its resource, so invalidating a factory's `all` (or
// any shorter prefix) refreshes everything below it.

export const authKeys = {
  all: ["auth"] as const,
  config: () => ["auth", "config"] as const,
  me: () => ["auth", "me"] as const,
}

export const accountKeys = {
  all: ["accounts"] as const,
  list: () => ["accounts", "list"] as const,
  detail: (id: string) => ["accounts", "detail", id] as const,
}

export const runKeys = {
  all: ["runs"] as const,
  byAccount: (accountId: string) => ["runs", "account", accountId] as const,
  detail: (runId: string) => ["runs", "detail", runId] as const,
}

export const messageKeys = {
  all: ["messages"] as const,
  search: (state: object) => ["messages", "search", state] as const,
  detail: (id: number, remote: boolean) => ["messages", "detail", id, remote] as const,
  folders: () => ["messages", "folders"] as const,
}

export const capabilityKeys = {
  all: ["capabilities"] as const,
}

export const triageKeys = {
  all: ["triage"] as const,
  runs: (accountId: string) => ["triage", "runs", accountId] as const,
  rules: (accountId: string) => ["triage", "rules", accountId] as const,
}
