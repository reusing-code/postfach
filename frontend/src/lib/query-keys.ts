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
