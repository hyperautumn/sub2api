import { apiClient } from '../client'

export interface WorkspaceLimits {
  rpm: number
  tpm: number
  concurrency: number
  spend_5h: number
  spend_day: number
  spend_month: number
}

export const emptyWorkspaceLimits = (): WorkspaceLimits => ({
  rpm: 0, tpm: 0, concurrency: 0, spend_5h: 0, spend_day: 0, spend_month: 0,
})

export interface WorkspaceModelRule {
  limits: WorkspaceLimits
  discount?: number
}
export interface WorkspacePolicy {
  limits: WorkspaceLimits
  models?: Record<string, WorkspaceModelRule>
  allowed_models?: string[]
  discount?: number
}
export interface WorkspaceKeyPolicy {
  mode: 'inherit' | 'ratio' | 'manual'
  ratio?: number
  limits: WorkspaceLimits
  models?: Record<string, WorkspaceLimits>
  allowed_models?: string[]
}
export interface WorkspaceMeter {
  scope: { scope: string; model?: string; key_id?: number; limits: WorkspaceLimits }
  used: WorkspaceLimits
}
export interface WorkspaceBillAmounts {
  api_key_id: number
  key_name: string
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  base_cost: number
  charged: number
}
export interface WorkspaceBillRow extends WorkspaceBillAmounts {
  id: number
  request_id: string
  model: string
  discount?: number
  created_at: string
}
export interface WorkspaceBillTotal extends WorkspaceBillAmounts {
  requests: number
}

const path = (id: number) => '/admin/users/' + id
const keyPolicyPath = (id: number, key: number) => path(id) + '/managed-keys/' + key + '/policy'

export const customerWorkspaceAPI = {
  async policy(id: number, signal?: AbortSignal) {
    const { data } = await apiClient.get<{ policy: WorkspacePolicy; meters: WorkspaceMeter[] }>(path(id) + '/workspace-policy', { signal })
    return data
  },
  async savePolicy(id: number, policy: WorkspacePolicy, section: 'access' | 'pricing') {
    await apiClient.put(path(id) + '/workspace-policy', policy, { params: { section } })
  },
  async keyPolicy(id: number, key: number, signal?: AbortSignal) {
    const { data } = await apiClient.get<{ policy: WorkspaceKeyPolicy; meters: WorkspaceMeter[]; customer_policy?: WorkspacePolicy }>(keyPolicyPath(id, key), { signal })
    return data
  },
  async saveKeyPolicy(id: number, key: number, policy: WorkspaceKeyPolicy) {
    await apiClient.put(keyPolicyPath(id, key), policy)
  },
  async billing(id: number, params: {
    start_date: string; end_date: string; api_key_id?: number; view?: 'summary'; page?: number; page_size?: number
  }, signal?: AbortSignal) {
    const { data } = await apiClient.get<{ rows: WorkspaceBillRow[]; by_key?: WorkspaceBillTotal[]; total: number }>(
      path(id) + '/workspace-billing', { params, signal },
    )
    return data
  },
}

export function workspaceModelIDs(value: string) {
  return [...new Set(value.toLowerCase().split(/[\s,，]+/).filter(Boolean))]
}
