import { saveAs } from 'file-saver'
import type { PaginatedResponse } from '@/types'

export function amount(value: number, digits = 2) {
  return new Intl.NumberFormat(undefined, {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  }).format(value)
}

export function exportCsv(filename: string, columns: string[], rows: (string | number)[][]) {
  const encode = (value: string | number) => {
    let text = String(value)
    if (typeof value === 'string' && /^[\s=+@-]/.test(text)) text = "'" + text
    return '"' + text.replace(/"/g, '""') + '"'
  }
  const csv = [columns, ...rows].map(row => row.map(encode).join(',')).join('\r\n')
  saveAs(new Blob(['\ufeff', csv], { type: 'text/csv;charset=utf-8' }), filename)
}

export async function collectPages<T>(fetchPage: (page: number) => Promise<PaginatedResponse<T>>, signal: AbortSignal) {
  const rows: T[] = []
  for (let page = 1; !signal.aborted; page++) {
    const result = await fetchPage(page)
    if (signal.aborted) break
    rows.push(...result.items)
    if (page >= result.pages || !result.items.length) break
  }
  return rows
}
