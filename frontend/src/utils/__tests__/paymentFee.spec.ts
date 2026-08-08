import { describe, expect, it } from 'vitest'

import {
  calculatePaymentBaseFromTotal,
  calculatePaymentFee,
  calculatePaymentTotal,
  normalizePaymentFeeMode,
} from '../paymentFee'

describe('payment fee calculation', () => {
  it('keeps multiplier mode compatible with the existing markup formula', () => {
    expect(calculatePaymentTotal(100, 1, 'multiplier', 2)).toBe(101)
    expect(calculatePaymentFee(10, 3.33, 'multiplier', 2)).toBe(0.34)
  })

  it('grosses up divisor mode and rounds to the currency precision', () => {
    expect(calculatePaymentTotal(100, 1, 'divisor', 2)).toBe(101.02)
    expect(calculatePaymentFee(100, 1, 'divisor', 2)).toBe(1.02)
    expect(calculatePaymentTotal(100, 1, 'divisor', 0)).toBe(102)
  })

  it('reconstructs the original base amount from rounded gateway totals', () => {
    expect(calculatePaymentBaseFromTotal(10.34, 3.33, 'multiplier', 2)).toBe(10)
    expect(calculatePaymentBaseFromTotal(101.02, 1, 'divisor', 2)).toBe(100)
  })

  it('defaults unknown and legacy modes to multiplier', () => {
    expect(normalizePaymentFeeMode(undefined)).toBe('multiplier')
    expect(normalizePaymentFeeMode('unknown')).toBe('multiplier')
  })

  it('rejects a divisor rate without a positive denominator', () => {
    expect(calculatePaymentTotal(100, 100, 'divisor', 2)).toBe(0)
  })
})
