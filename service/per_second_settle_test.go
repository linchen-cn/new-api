package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTryPerSecondSettle(t *testing.T) {
	originalQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = originalQuotaPerUnit })

	ms := func(v float64) *float64 { return &v }

	tests := []struct {
		name              string
		useSecondPrice    bool
		modelPrice        float64
		secondRolePrices  map[string]float64
		secondPriceRole   string
		groupRatio        float64
		usage             *dto.Usage
		wantApplied       bool
		wantQuota         int
		wantBilledSeconds int
		wantDurationMs    float64
	}{
		{
			name:              "25080ms 向上取整为 26 秒，分组倍率 0.5",
			useSecondPrice:    true,
			modelPrice:        0.1,
			groupRatio:        0.5,
			usage:             &dto.Usage{DurationMs: ms(25080)},
			wantApplied:       true,
			wantQuota:         650000,
			wantBilledSeconds: 26,
			wantDurationMs:    25080,
		},
		{
			name:              "整除边界 25000ms 计 25 秒",
			useSecondPrice:    true,
			modelPrice:        0.1,
			groupRatio:        0.5,
			usage:             &dto.Usage{DurationMs: ms(25000)},
			wantApplied:       true,
			wantQuota:         625000,
			wantBilledSeconds: 25,
			wantDurationMs:    25000,
		},
		{
			name:              "分组倍率 1 时全额计费",
			useSecondPrice:    true,
			modelPrice:        0.1,
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(25080)},
			wantApplied:       true,
			wantQuota:         1300000,
			wantBilledSeconds: 26,
			wantDurationMs:    25080,
		},
		{
			name:              "1ms 也向上取整为 1 秒",
			useSecondPrice:    true,
			modelPrice:        0.5,
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(1)},
			wantApplied:       true,
			wantQuota:         250000,
			wantBilledSeconds: 1,
			wantDurationMs:    1,
		},
		{
			name:           "上游未返回时长按 0 秒计费并退预扣",
			useSecondPrice: true,
			modelPrice:     0.1,
			groupRatio:     0.5,
			usage:          &dto.Usage{},
			wantApplied:    true,
		},
		{
			name:           "usage 为 nil 按 0 秒计费",
			useSecondPrice: true,
			modelPrice:     0.1,
			groupRatio:     0.5,
			usage:          nil,
			wantApplied:    true,
		},
		{
			name:           "时长为 0 按 0 秒计费",
			useSecondPrice: true,
			modelPrice:     0.1,
			groupRatio:     0.5,
			usage:          &dto.Usage{DurationMs: ms(0)},
			wantApplied:    true,
		},
		{
			name:              "role 命中独立单价（视频翻配）",
			useSecondPrice:    true,
			modelPrice:        0.1,
			secondRolePrices:  map[string]float64{"dubbing_video": 0.3},
			secondPriceRole:   "dubbing_video",
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(25080)},
			wantApplied:       true,
			wantQuota:         3900000,
			wantBilledSeconds: 26,
			wantDurationMs:    25080,
		},
		{
			name:              "role 未配置价格时回退默认单价",
			useSecondPrice:    true,
			modelPrice:        0.1,
			secondRolePrices:  map[string]float64{"dubbing_video": 0.3},
			secondPriceRole:   "separate_audio",
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(25080)},
			wantApplied:       true,
			wantQuota:         1300000,
			wantBilledSeconds: 26,
			wantDurationMs:    25080,
		},
		{
			name:              "默认 role（文生音频）始终使用默认单价",
			useSecondPrice:    true,
			modelPrice:        0.1,
			secondRolePrices:  map[string]float64{"dubbing_video": 0.3},
			secondPriceRole:   "",
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(25000)},
			wantApplied:       true,
			wantQuota:         1250000,
			wantBilledSeconds: 25,
			wantDurationMs:    25000,
		},
		{
			name:              "role 单价显式为 0 时按 0 计费",
			useSecondPrice:    true,
			modelPrice:        0.1,
			secondRolePrices:  map[string]float64{"separate_audio": 0},
			secondPriceRole:   "separate_audio",
			groupRatio:        1,
			usage:             &dto.Usage{DurationMs: ms(25080)},
			wantApplied:       true,
			wantQuota:         0,
			wantBilledSeconds: 26,
			wantDurationMs:    25080,
		},
		{
			name:           "非按秒计费模式不生效",
			useSecondPrice: false,
			modelPrice:     0.1,
			groupRatio:     0.5,
			usage:          &dto.Usage{DurationMs: ms(25080)},
			wantApplied:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			relayInfo := &relaycommon.RelayInfo{
				PriceData: types.PriceData{
					UseSecondPrice:   tt.useSecondPrice,
					ModelPrice:       tt.modelPrice,
					SecondRolePrices: tt.secondRolePrices,
					SecondPriceRole:  tt.secondPriceRole,
					GroupRatioInfo:   types.GroupRatioInfo{GroupRatio: tt.groupRatio},
				},
			}
			applied, quota, billedSeconds, durationMs := TryPerSecondSettle(relayInfo, tt.usage)
			require.Equal(t, tt.wantApplied, applied)
			assert.Equal(t, tt.wantQuota, quota)
			assert.Equal(t, tt.wantBilledSeconds, billedSeconds)
			assert.Equal(t, tt.wantDurationMs, durationMs)
		})
	}
}
