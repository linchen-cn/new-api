package billing_setting

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/samber/lo"
)

const (
	BillingModeRatio      = "ratio"
	BillingModeTieredExpr = "tiered_expr"
	BillingModePerSecond  = "per_second"
	BillingModeField      = "billing_mode"
	BillingExprField      = "billing_expr"

	// 视频分档计费方式
	VideoBillingModePerSecond = "per_second"
	VideoBillingModePerToken  = "per_token"
)

// VideoPriceSetting 视频模型按分辨率与是否含视频输入配置的单价。
// Mode 为 per_second 时 Prices 表示元/秒；为 per_token 时表示元/百万 token。
// Prices 的 key 为分辨率（480p/720p/1080p/4k），含视频输入时追加 "_video" 后缀。
// 未配置或单价为 0 的档位回退到模型原有的系数 / 倍率计费。
type VideoPriceSetting struct {
	Mode   string             `json:"mode"`
	Prices map[string]float64 `json:"prices"`
}

// BillingSetting is managed by config.GlobalConfig.Register.
// DB keys: billing_setting.billing_mode, billing_setting.billing_expr, billing_setting.role_price,
// billing_setting.video_price
type BillingSetting struct {
	BillingMode map[string]string `json:"billing_mode"`
	BillingExpr map[string]string `json:"billing_expr"`
	// RolePrice 按秒计费时按请求 content.role 区分的单价（美元/秒）：model -> role -> price。
	// role 为空（文生音频）使用 ModelPrice；未配置的 role 回退 ModelPrice。
	RolePrice map[string]map[string]float64 `json:"role_price"`
	// VideoPrice 视频模型按分辨率与是否含视频输入配置的单价：model -> 分档配置。
	VideoPrice map[string]VideoPriceSetting `json:"video_price"`
}

var billingSetting = BillingSetting{
	BillingMode: make(map[string]string),
	BillingExpr: make(map[string]string),
	RolePrice:   make(map[string]map[string]float64),
	VideoPrice:  make(map[string]VideoPriceSetting),
}

func init() {
	config.GlobalConfig.Register("billing_setting", &billingSetting)
}

// ---------------------------------------------------------------------------
// Read accessors (hot path, must be fast)
// ---------------------------------------------------------------------------

func GetBillingMode(model string) string {
	if mode, ok := billingSetting.BillingMode[model]; ok {
		return mode
	}
	return BillingModeRatio
}

func GetBillingExpr(model string) (string, bool) {
	expr, ok := billingSetting.BillingExpr[model]
	return expr, ok
}

func GetBillingModeCopy() map[string]string {
	return lo.Assign(billingSetting.BillingMode)
}

func GetBillingExprCopy() map[string]string {
	return lo.Assign(billingSetting.BillingExpr)
}

// GetPerSecondRolePrices 返回模型按 role 区分的按秒单价（只读，调用方不得修改）
func GetPerSecondRolePrices(model string) map[string]float64 {
	return billingSetting.RolePrice[model]
}

// GetVideoPrice 返回模型的视频分档单价配置（只读，调用方不得修改）
func GetVideoPrice(model string) (VideoPriceSetting, bool) {
	setting, ok := billingSetting.VideoPrice[model]
	return setting, ok
}

// VideoPriceKey 组合分档价格 key：分辨率转小写，2160p 归一到 4k，
// 含视频输入时追加 "_video" 后缀。
func VideoPriceKey(resolution string, withVideo bool) string {
	key := strings.ToLower(strings.TrimSpace(resolution))
	if key == "2160p" {
		key = "4k"
	}
	if withVideo {
		key += "_video"
	}
	return key
}

// Price 按分辨率与是否含视频输入取单价，未配置该档位时 ok 为 false。
func (s VideoPriceSetting) Price(resolution string, withVideo bool) (float64, bool) {
	price, ok := s.Prices[VideoPriceKey(resolution, withVideo)]
	return price, ok
}

// HasAnyPrice 是否至少配置了一个大于 0 的档位单价。
// 仅创建分档配置但未填写任何价格时，视为未配置计费。
func (s VideoPriceSetting) HasAnyPrice() bool {
	for _, price := range s.Prices {
		if price > 0 {
			return true
		}
	}
	return false
}

// HasVideoPrice 模型是否配置了有效的视频分档单价。
func HasVideoPrice(model string) bool {
	setting, ok := GetVideoPrice(model)
	return ok && setting.HasAnyPrice()
}

func GetPricingSyncData(base map[string]any) map[string]any {
	extra := make(map[string]any, 2)
	if modes := GetBillingModeCopy(); len(modes) > 0 {
		extra[BillingModeField] = modes
	}
	if exprs := GetBillingExprCopy(); len(exprs) > 0 {
		extra[BillingExprField] = exprs
	}
	return lo.Assign(base, extra)
}

// ---------------------------------------------------------------------------
// Smoke test (called externally for validation before save)
// ---------------------------------------------------------------------------

func SmokeTestExpr(exprStr string) error {
	return smokeTestExpr(exprStr)
}

func smokeTestExpr(exprStr string) error {
	vectors := []billingexpr.TokenParams{
		{P: 0, C: 0, Len: 0},
		{P: 1000, C: 1000, Len: 1000},
		{P: 100000, C: 100000, Len: 100000},
		{P: 1000000, C: 1000000, Len: 1000000},
	}
	requests := []billingexpr.RequestInput{
		{},
		{
			Headers: map[string]string{
				"anthropic-beta": "fast-mode-2026-02-01",
			},
			Body: []byte(`{"service_tier":"fast","stream_options":{"include_usage":true},"messages":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21]}`),
		},
	}

	for _, v := range vectors {
		for _, request := range requests {
			result, _, err := billingexpr.RunExprWithRequest(exprStr, v, request)
			if err != nil {
				return fmt.Errorf("vector {p=%g, c=%g}: run failed: %w", v.P, v.C, err)
			}
			if result < 0 {
				return fmt.Errorf("vector {p=%g, c=%g}: result %f < 0", v.P, v.C, result)
			}
		}
	}
	return nil
}
