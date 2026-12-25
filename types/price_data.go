package types

import "fmt"

type GroupRatioInfo struct {
	GroupRatio        float64
	GroupSpecialRatio float64
	HasSpecialRatio   bool
}

type PriceData struct {
	FreeModel            bool
	ModelPrice           float64
	ModelRatio           float64
	CompletionRatio      float64
	CacheRatio           float64
	CacheCreationRatio   float64
	CacheCreation5mRatio float64
	CacheCreation1hRatio float64
	ImageRatio           float64
	AudioRatio           float64
	AudioCompletionRatio float64
	OtherRatios          map[string]float64
	UsePrice             bool
	UseSecondPrice       bool // 按秒计费：ModelPrice 为美元/秒单价
	VideoPrice           float64 // 视频分档单价快照（per_second: 元/秒；per_token: 元/百万 token）
	VideoPriceTier       string  // 命中的视频分档档位（如 1080p / 1080p_video），用于结算日志回溯
	VideoPriceMode       string  // 视频分档计费方式：per_second / per_token，空串表示未启用分档单价
	SecondRolePrices     map[string]float64 // 按秒计费时按 content.role 区分的单价快照（role -> 美元/秒）
	SecondPriceRole      string             // 适配器识别出的计费 role，空串表示默认（文生音频）
	Quota                int // 按次计费的最终额度（MJ / Task）
	QuotaToPreConsume    int // 按量计费的预消耗额度
	GroupRatioInfo       GroupRatioInfo
}

// EffectiveSecondPrice 返回按秒计费实际使用的单价：role 配置了价格时用 role 价，否则回退默认单价
func (p *PriceData) EffectiveSecondPrice() float64 {
	if rolePrice, ok := p.SecondRolePrices[p.SecondPriceRole]; ok {
		return rolePrice
	}
	return p.ModelPrice
}

func (p *PriceData) AddOtherRatio(key string, ratio float64) {
	if p.OtherRatios == nil {
		p.OtherRatios = make(map[string]float64)
	}
	if ratio <= 0 {
		return
	}
	p.OtherRatios[key] = ratio
}

func (p *PriceData) ToSetting() string {
	return fmt.Sprintf("ModelPrice: %f, ModelRatio: %f, CompletionRatio: %f, CacheRatio: %f, GroupRatio: %f, UsePrice: %t, CacheCreationRatio: %f, CacheCreation5mRatio: %f, CacheCreation1hRatio: %f, QuotaToPreConsume: %d, ImageRatio: %f, AudioRatio: %f, AudioCompletionRatio: %f", p.ModelPrice, p.ModelRatio, p.CompletionRatio, p.CacheRatio, p.GroupRatioInfo.GroupRatio, p.UsePrice, p.CacheCreationRatio, p.CacheCreation5mRatio, p.CacheCreation1hRatio, p.QuotaToPreConsume, p.ImageRatio, p.AudioRatio, p.AudioCompletionRatio)
}
