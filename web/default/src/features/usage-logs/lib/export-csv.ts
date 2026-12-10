/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { api } from '@/lib/api'
import type { GetLogsParams } from '../types'
import { buildApiParams } from './utils'

export interface ExportCommonLogsOptions {
  isAdmin: boolean
  searchParams: Record<string, unknown>
}

export interface ExportCommonLogsResult {
  exported: number
  truncated: boolean
}

function downloadBlob(blob: Blob): void {
  const timestamp = new Date().toISOString().replaceAll(/[^\d]/g, '').slice(0, 14)
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `usage-logs-${timestamp}.csv`
  document.body.appendChild(link)
  link.click()
  link.remove()
  URL.revokeObjectURL(url)
}

/**
 * Download the current query result as a CSV produced by the backend.
 * The server queries all matching rows (capped at its export limit) in one
 * request, so the browser does not page through the list endpoint.
 */
export async function exportCommonLogsCsv(
  options: ExportCommonLogsOptions
): Promise<ExportCommonLogsResult> {
  const params = buildApiParams({
    page: 1,
    pageSize: 1,
    searchParams: options.searchParams,
    columnFilters: [],
    isAdmin: options.isAdmin,
  })
  const queryParams: GetLogsParams = { ...params }
  delete queryParams.p
  delete queryParams.page_size

  const path = options.isAdmin ? '/api/log/export' : '/api/log/self/export'
  const res = await api.get(path, {
    params: queryParams,
    responseType: 'blob',
    disableDuplicate: true,
  })
  const blob = res.data as Blob
  if (!blob || blob.size === 0) {
    throw new Error('empty export')
  }
  downloadBlob(blob)

  return {
    exported: Number(res.headers['x-export-count'] ?? 0),
    truncated: String(res.headers['x-export-truncated'] ?? '') === '1',
  }
}
