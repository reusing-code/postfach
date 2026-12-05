import { del, get, post, put } from "@/lib/api"
import type { Account, AccountInput, ConnectionInput, ImportAccountInput, RemoteFolder } from "@/types/account"

export async function listAccounts(): Promise<Account[]> {
  const res = await get<{ items: Account[] }>("/accounts")
  return res.items
}

export function getAccount(id: string): Promise<Account> {
  return get<Account>(`/accounts/${id}`)
}

export function createAccount(input: AccountInput): Promise<Account> {
  return post<Account>("/accounts", input)
}

export function updateAccount(id: string, input: AccountInput | ImportAccountInput): Promise<Account> {
  return put<Account>(`/accounts/${id}`, input)
}

export function deleteAccount(id: string): Promise<void> {
  return del(`/accounts/${id}`)
}

export function testConnection(input: ConnectionInput): Promise<{ ok: boolean }> {
  return post<{ ok: boolean }>("/accounts/test", input)
}

export async function loadFolders(input: ConnectionInput): Promise<RemoteFolder[]> {
  const res = await post<{ folders: RemoteFolder[] }>("/accounts/folders", input)
  return res.folders
}
