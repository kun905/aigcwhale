const money = new Intl.NumberFormat('en-US', {
  style: 'currency', currency: 'USD', minimumFractionDigits: 2, maximumFractionDigits: 6
})

export function usd(value: number | null | undefined) {
  if (value == null || !Number.isFinite(value)) return '—'
  return money.format(value)
}

export function count(value: number | null | undefined) {
  if (value == null || !Number.isFinite(value)) return '—'
  return value.toLocaleString()
}

export function compact(value: number | null | undefined) {
  if (value == null || !Number.isFinite(value)) return '—'
  if (value >= 1e9) return (value / 1e9).toFixed(2) + 'B'
  if (value >= 1e6) return (value / 1e6).toFixed(2) + 'M'
  if (value >= 1e4) return (value / 1e3).toFixed(1) + 'K'
  return count(value)
}

export function duration(ms: number | null | undefined) {
  if (ms == null || !Number.isFinite(ms)) return '—'
  return ms < 1000 ? Math.round(ms) + ' ms' : (ms / 1000).toFixed(2) + ' s'
}

export interface UsagePoint {
  date: string
  actual_cost: number
  requests: number
  total_tokens: number
}
