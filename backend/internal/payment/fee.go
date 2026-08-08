package payment

import (
	"github.com/shopspring/decimal"
)

func CalculatePayAmount(rechargeAmount float64, feeRate float64) string {
	return CalculatePayAmountForCurrencyWithMode(rechargeAmount, feeRate, "multiplier", DefaultPaymentCurrency)
}

// CalculatePayAmountForCurrency 按币种精度计算应付金额，手续费向上取整到该币种最小支付单位。
func CalculatePayAmountForCurrency(rechargeAmount float64, feeRate float64, currency string) string {
	return CalculatePayAmountForCurrencyWithMode(rechargeAmount, feeRate, "multiplier", currency)
}

// CalculatePayAmountForCurrencyWithMode calculates the gateway amount using
// either a markup (multiplier) or gross-up (divisor) fee formula. The result is
// rounded up to the currency's smallest unit so the configured fee is never
// under-collected after payment-provider rounding.
func CalculatePayAmountForCurrencyWithMode(rechargeAmount float64, feeRate float64, mode, currency string) string {
	fractionDigits := int32(CurrencyMaxFractionDigits(currency))
	amount := decimal.NewFromFloat(rechargeAmount)
	if feeRate <= 0 {
		return amount.StringFixed(fractionDigits)
	}
	rate := decimal.NewFromFloat(feeRate).Div(decimal.NewFromInt(100))
	var total decimal.Decimal
	if mode == "divisor" {
		if feeRate >= 100 {
			return ""
		}
		total = amount.Div(decimal.NewFromInt(1).Sub(rate))
	} else {
		total = amount.Mul(decimal.NewFromInt(1).Add(rate))
	}
	return total.RoundUp(fractionDigits).StringFixed(fractionDigits)
}
