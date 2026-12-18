/** Formatting helpers for bytes, rates, timestamps and delays. */

/** Format a byte count with binary units (KB = 1024 B). */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  const digits = value >= 100 || i === 0 ? 0 : 1
  return `${value.toFixed(digits)} ${units[i]}`
}

/** Format a transfer rate (bytes per second) as KB/s or MB/s. */
export function formatRate(bytesPerSecond: number): string {
  if (!Number.isFinite(bytesPerSecond) || bytesPerSecond <= 0) return '0 KB/s'
  if (bytesPerSecond >= 1024 * 1024) {
    return `${(bytesPerSecond / (1024 * 1024)).toFixed(2)} MB/s`
  }
  return `${(bytesPerSecond / 1024).toFixed(1)} KB/s`
}

/** Format an ISO timestamp as a local "MM-DD HH:mm" string. */
export function formatTime(iso: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** Format an ISO timestamp as a relative "x 分钟前" string. */
export function formatRelative(iso: string): string {
  if (!iso) return '从未同步'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const diff = Date.now() - d.getTime()
  if (diff < 0) return '刚刚'
  const min = Math.floor(diff / 60000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  const hr = Math.floor(min / 60)
  if (hr < 24) return `${hr} 小时前`
  const day = Math.floor(hr / 24)
  return `${day} 天前`
}

/**
 * Delay badge class.
 * undefined or 0 -> not measured yet; negative -> timeout/measurement failure.
 * lowMs / medMs are the user-configurable thresholds (default 150/400).
 */
export function delayClass(delay: number | undefined, lowMs = 150, medMs = 400): string {
  if (delay === undefined || delay === 0) return 'none'
  if (delay < 0) return 'bad'
  if (delay < lowMs) return 'good'
  if (delay < medMs) return 'mid'
  return 'bad'
}

/** Delay label: '—' when never measured, '超时' when the probe failed. */
export function delayText(delay: number | undefined): string {
  if (delay === undefined || delay === 0) return '—'
  if (delay < 0) return '超时'
  return `${delay}ms`
}
