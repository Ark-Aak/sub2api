import type { UserBalancePackage } from '@/types/payment'

export type BalancePackageDisplayStatus = UserBalancePackage['status'] | 'scheduled'

export function isBalancePackageSpendable(
  balancePackage: UserBalancePackage,
  now: Date = new Date(),
): boolean {
  const startsAt = new Date(balancePackage.starts_at).getTime()
  const expiresAt = new Date(balancePackage.expires_at).getTime()
  const currentTime = now.getTime()

  return balancePackage.status === 'active'
    && Number.isFinite(startsAt)
    && Number.isFinite(expiresAt)
    && startsAt <= currentTime
    && expiresAt > currentTime
}

export function balancePackageDisplayStatus(
  balancePackage: UserBalancePackage,
  now: Date = new Date(),
): BalancePackageDisplayStatus {
  if (balancePackage.status !== 'active') return balancePackage.status

  const expiresAt = new Date(balancePackage.expires_at).getTime()
  if (Number.isFinite(expiresAt) && expiresAt <= now.getTime()) return 'expired'
  const startsAt = new Date(balancePackage.starts_at).getTime()
  if (Number.isFinite(startsAt) && startsAt > now.getTime()) return 'scheduled'
  return 'active'
}

export function balancePackageStatusClass(status: BalancePackageDisplayStatus): string {
  if (status === 'active') {
    return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  }
  if (status === 'scheduled') {
    return 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300'
  }
  if (status === 'exhausted') {
    return 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
  }
  if (status === 'voided' || status === 'refunded') {
    return 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  }
  return 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
}

export function formatBalancePackageAmount(value: number | null | undefined): string {
  const amount = Number(value || 0)
  if (!Number.isFinite(amount)) return '$0.00'
  const fractionDigits = amount > 0 && amount < 0.01 ? 6 : 2
  return `$${amount.toFixed(fractionDigits)}`
}

export function balancePackageEffectiveAvailable(
  balancePackage: UserBalancePackage,
  now: Date = new Date(),
): number {
  return isBalancePackageSpendable(balancePackage, now)
    ? Math.max(0, Number(balancePackage.effective_available || 0))
    : 0
}

export function balancePackageProgress(remaining: number, total: number): number {
  const normalizedTotal = Number(total)
  if (!Number.isFinite(normalizedTotal) || normalizedTotal <= 0) return 0
  const used = normalizedTotal - Number(remaining || 0)
  return Math.min(100, Math.max(0, (used / normalizedTotal) * 100))
}

export function balancePackageLimitProgress(usage: number, limit?: number | null): number {
  const normalizedLimit = Number(limit)
  if (limit == null || !Number.isFinite(normalizedLimit) || normalizedLimit <= 0) return 0
  return Math.min(100, Math.max(0, (Number(usage || 0) / normalizedLimit) * 100))
}
