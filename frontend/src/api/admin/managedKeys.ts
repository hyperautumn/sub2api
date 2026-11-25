import { apiClient } from '../client'
import type { ApiKey, CreateApiKeyRequest, Group, PaginatedResponse, UpdateApiKeyRequest } from '@/types'
import type { WorkspaceMeter } from './customerWorkspace'

export type ManagedKey = Omit<ApiKey, 'status'> & { status: ApiKey['status'] | 'disabled' }
export type ManagedKeyWithSpending = ManagedKey & {
  uncapped_spending: { five_hour: number; one_day: number; today?: number; seven_day: number; total: number }
}

const path = (userId: number) => '/admin/users/' + userId

export const managedKeysAPI = {
  async list(userId: number, page: number, pageSize: number, signal?: AbortSignal) {
    const { data } = await apiClient.get<PaginatedResponse<ManagedKey>>(path(userId) + '/api-keys', {
      params: { page, page_size: pageSize },
      signal,
    })
    return data
  },
  async listWithSpending(userId: number, page: number, pageSize: number, signal?: AbortSignal) {
    const { data } = await apiClient.get<PaginatedResponse<ManagedKeyWithSpending> & { account_spending?: WorkspaceMeter }>(path(userId) + '/managed-keys', {
      params: { page, page_size: pageSize },
      signal,
    })
    return data
  },
  async groups(userId: number, signal?: AbortSignal) {
    const { data } = await apiClient.get<Group[]>(path(userId) + '/managed-key-groups', { signal })
    return data
  },
  async create(userId: number, input: CreateApiKeyRequest, idempotencyKey: string) {
    const { data } = await apiClient.post<ManagedKey>(path(userId) + '/managed-keys', input, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
    return data
  },
  async createBatch(userId: number, input: { count: number; group_id: number | null } | { source_key_ids: number[] }, idempotencyKey: string) {
    const { data } = await apiClient.post<{ count: number }>(path(userId) + '/managed-keys/batch', input, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
    return data
  },
  async update(userId: number, keyId: number, input: UpdateApiKeyRequest) {
    const { data } = await apiClient.put<ManagedKey>(path(userId) + '/managed-keys/' + keyId, input)
    return data
  },
  async remove(userId: number, keyId: number) {
    await apiClient.delete(path(userId) + '/managed-keys/' + keyId)
  },
}
