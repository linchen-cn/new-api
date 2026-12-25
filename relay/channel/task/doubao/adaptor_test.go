package doubao

import (
	"bytes"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEstimateBillingUsesVideoTierPriceFromMetadata(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{"doubao-video-tier-test":{"mode":"per_second","prices":{"1080p":0.04,"1080p_video":0.1}}}`,
	}))

	// resolution / duration 都在 metadata 中传递给上游
	body := `{"model":"doubao-video-tier-test","prompt":"城市夜景",` +
		`"metadata":{"resolution":"1080P","duration":6,` +
		`"content":[{"type":"video_url","video_url":{"url":"https://a.example/ref.mp4"}}]}}`

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest("POST", "/v1/videos", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	_, err := common.GetRequestBody(c)
	require.NoError(t, err)

	info := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		OriginModelName: "doubao-video-tier-test",
	}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}

	ratios := adaptor.EstimateBilling(c, info)

	require.Equal(t, map[string]float64{"seconds": 6}, ratios)
	require.Equal(t, 0.1, info.PriceData.VideoPrice)
	require.Equal(t, int(0.1*common.QuotaPerUnit), info.PriceData.Quota)
}
