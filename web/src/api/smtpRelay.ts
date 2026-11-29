import api from './client'
import type { ApiResponse, PaginatedResponse, SMTPCredential, SMTPCredentialCreateInput, SMTPCredentialCreateResponse } from './types'

export const smtpRelayApi = {
  list(page = 0, size = 20) {
    return api.get<PaginatedResponse<SMTPCredential>>('/workspaces/current/smtp-credentials', { params: { page, size } })
  },
  create(payload: SMTPCredentialCreateInput) {
    const body: Record<string, any> = { name: payload.name }
    if (payload.username) body.username = payload.username
    if (payload.allowed_ips && payload.allowed_ips.length > 0) body.allowed_ips = payload.allowed_ips
    if (payload.domain_scope) body.domain_scope = payload.domain_scope
    if (payload.connection_type) body.connection_type = payload.connection_type
    if (payload.domain) body.domain = payload.domain
    return api.post<ApiResponse<SMTPCredentialCreateResponse>>('/workspaces/current/smtp-credentials', body)
  },
  update(id: number, payload: { name: string; username: string }) {
    return api.put<ApiResponse<SMTPCredential>>(`/workspaces/current/smtp-credentials/${id}`, payload)
  },
  revoke(id: number) {
    return api.post(`/workspaces/current/smtp-credentials/${id}/revoke`)
  },
  delete(id: number) {
    return api.delete(`/workspaces/current/smtp-credentials/${id}`)
  },
}
