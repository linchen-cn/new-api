package helper

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelPriceHelperTieredUsesPreloadedRequestInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"tiered-test-model":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"tiered-test-model":"param(\"stream\") == true ? tier(\"stream\", p * 3) : tier(\"base\", p * 2)"}`,
	}))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/api/channel/test/1", nil)
	req.Body = nil
	req.ContentLength = 0
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Set("group", "default")

	info := &relaycommon.RelayInfo{
		OriginModelName: "tiered-test-model",
		UserGroup:       "default",
		UsingGroup:      "default",
		RequestHeaders:  map[string]string{"Content-Type": "application/json"},
		BillingRequestInput: &billingexpr.RequestInput{
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    []byte(`{"stream":true}`),
		},
	}

	priceData, err := ModelPriceHelper(ctx, info, 1000, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.Equal(t, 1500, priceData.QuotaToPreConsume)
	require.NotNil(t, info.TieredBillingSnapshot)
	require.Equal(t, "stream", info.TieredBillingSnapshot.EstimatedTier)
	require.Equal(t, billing_setting.BillingModeTieredExpr, info.TieredBillingSnapshot.BillingMode)
	require.Equal(t, common.QuotaPerUnit, info.TieredBillingSnapshot.QuotaPerUnit)
}

func TestModelPriceHelperPerSecondSnapshotsRolePrices(t *testing.T) {
	gin.SetMode(gin.TestMode)

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	savedModelPrice := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedModelPrice))
	})

	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"second-role-test-model":0.1}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"second-role-test-model":"per_second"}`,
		"billing_setting.role_price":   `{"second-role-test-model":{"dubbing_video":0.3,"separate_audio":0.2}}`,
	}))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	req.Body = nil
	req.ContentLength = 0
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Set("group", "default")

	info := &relaycommon.RelayInfo{
		OriginModelName: "second-role-test-model",
		UserGroup:       "default",
		UsingGroup:      "default",
	}

	priceData, err := ModelPriceHelper(ctx, info, 10, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.True(t, priceData.UseSecondPrice)
	require.Equal(t, 0.1, priceData.ModelPrice)
	require.Equal(t, map[string]float64{"dubbing_video": 0.3, "separate_audio": 0.2}, priceData.SecondRolePrices)
	// 预扣仍按默认单价与固定估算秒数，结算时按 role 单价多退少补
	require.Equal(t, int(0.1*10*common.QuotaPerUnit*priceData.GroupRatioInfo.GroupRatio), priceData.QuotaToPreConsume)
}

// newPerCallTestContext 构造 ModelPriceHelperPerCall 使用的最小 gin 上下文。
func newPerCallTestContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	req.Body = nil
	req.ContentLength = 0
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Set("group", "default")
	return ctx
}

func TestModelPriceHelperPerCallAllowsVideoTierOnlyModel(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	// 模型只配置了视频分档单价，没有按次价格和模型倍率
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{"video-tier-percall-model":{"mode":"per_second","prices":{"720p":0.02,"720p_video":0.05}}}`,
	}))

	info := &relaycommon.RelayInfo{
		OriginModelName: "video-tier-percall-model",
		UserGroup:       "default",
		UsingGroup:      "default",
	}

	priceData, err := ModelPriceHelperPerCall(newPerCallTestContext(), info)
	require.NoError(t, err)
	// 占位价格：由适配器 EstimateBilling 按请求档位覆盖单价与额度
	require.False(t, priceData.UsePrice)
	require.Equal(t, -1.0, priceData.ModelPrice)
	require.Equal(t, 0, priceData.Quota)
	require.False(t, priceData.FreeModel)
}

func TestModelPriceHelperPerCallVideoTierWithoutPricesStillRejected(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	// 仅创建分档配置但未填写任何价格，视为未配置计费
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{"video-tier-percall-model":{"mode":"per_second","prices":{}}}`,
	}))

	info := &relaycommon.RelayInfo{
		OriginModelName: "video-tier-percall-model",
		UserGroup:       "default",
		UsingGroup:      "default",
	}

	_, err := ModelPriceHelperPerCall(newPerCallTestContext(), info)
	require.Error(t, err)
	require.Contains(t, err.Error(), "尚未由管理员配置")
}

func TestHasModelBillingConfigWithVideoTierOnly(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{"video-tier-percall-model":{"mode":"per_token","prices":{"4k":2.5}}}`,
	}))

	require.True(t, HasModelBillingConfig("video-tier-percall-model"))
}
