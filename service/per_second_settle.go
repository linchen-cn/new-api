package service

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/shopspring/decimal"
)

// TryPerSecondSettle 检查请求是否使用按秒计费，若是则按上游返回的 usage.duration_ms
// 向上取整到秒计算实际额度（使用预扣时冻结的价格与分组倍率）。返回：
//   - applied=true, quota, billedSeconds, durationMs  按秒计费生效
//   - applied=false, 0, 0, 0                          不适用（调用方走原有逻辑）
//
// 上游未返回有效时长时按 0 秒计费（applied=true、quota=0），退还预扣，不回退 token 计费。
func TryPerSecondSettle(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) (applied bool, quota int, billedSeconds int, durationMs float64) {
	if !relayInfo.PriceData.UseSecondPrice {
		return false, 0, 0, 0
	}
	if usage == nil || usage.DurationMs == nil || *usage.DurationMs <= 0 {
		return true, 0, 0, 0
	}

	price := relayInfo.PriceData.EffectiveSecondPrice()

	durationMs = *usage.DurationMs
	billedSeconds = int(math.Ceil(durationMs / 1000))
	quota = int(decimal.NewFromInt(int64(billedSeconds)).
		Mul(decimal.NewFromFloat(price)).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit)).
		Mul(decimal.NewFromFloat(relayInfo.PriceData.GroupRatioInfo.GroupRatio)).
		Round(0).
		IntPart())
	return true, quota, billedSeconds, durationMs
}
