export type PaymentFeeMode = 'multiplier' | 'divisor'

export function normalizePaymentFeeMode(mode?: string | null): PaymentFeeMode {
  return mode?.toLowerCase() === 'divisor' ? 'divisor' : 'multiplier'
}

export function calculatePaymentTotal(
  baseAmount: number,
  feeRate: number,
  mode: PaymentFeeMode | string | null | undefined,
  fractionDigits: number,
): number {
  if (!Number.isFinite(baseAmount) || baseAmount <= 0) return Math.max(0, baseAmount || 0)
  if (!Number.isFinite(feeRate) || feeRate <= 0) return roundPaymentAmount(baseAmount, fractionDigits)

  const normalizedMode = normalizePaymentFeeMode(mode)
  if (normalizedMode === 'divisor' && feeRate >= 100) return 0

  const rawTotal = normalizedMode === 'divisor'
    ? baseAmount / (1 - feeRate / 100)
    : baseAmount * (1 + feeRate / 100)
  return ceilPaymentAmount(rawTotal, fractionDigits)
}

export function calculatePaymentFee(
  baseAmount: number,
  feeRate: number,
  mode: PaymentFeeMode | string | null | undefined,
  fractionDigits: number,
): number {
  const total = calculatePaymentTotal(baseAmount, feeRate, mode, fractionDigits)
  return Math.max(0, roundPaymentAmount(total - baseAmount, fractionDigits))
}

export function calculatePaymentBaseFromTotal(
  totalAmount: number,
  feeRate: number,
  mode: PaymentFeeMode | string | null | undefined,
  fractionDigits: number,
): number {
  if (!Number.isFinite(totalAmount) || totalAmount <= 0) return Math.max(0, totalAmount || 0)
  if (!Number.isFinite(feeRate) || feeRate <= 0) return roundPaymentAmount(totalAmount, fractionDigits)

  const normalizedMode = normalizePaymentFeeMode(mode)
  const rawBase = normalizedMode === 'divisor'
    ? totalAmount * (1 - feeRate / 100)
    : totalAmount / (1 + feeRate / 100)
  // Gateway totals are rounded upward, so floor the inverse to the smallest
  // currency unit to avoid displaying a base amount larger than requested.
  return floorPaymentAmount(rawBase, fractionDigits)
}

function roundPaymentAmount(value: number, fractionDigits: number): number {
  const factor = 10 ** Math.max(0, fractionDigits)
  return Math.round(value * factor) / factor
}

function ceilPaymentAmount(value: number, fractionDigits: number): number {
  const factor = 10 ** Math.max(0, fractionDigits)
  return Math.ceil(value * factor - 1e-9) / factor
}

function floorPaymentAmount(value: number, fractionDigits: number): number {
  const factor = 10 ** Math.max(0, fractionDigits)
  return Math.floor(value * factor + 1e-9) / factor
}
