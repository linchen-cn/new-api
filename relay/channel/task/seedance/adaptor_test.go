package seedance

import (
	"bytes"
	"math"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest("POST", "/pg/video/generations", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	// Pre-populate body storage so BuildRequestBody can read the cached body.
	_, err := common.GetRequestBody(c)
	require.NoError(t, err)
	return c
}

func decodeBody(t *testing.T, r interface{ Read([]byte) (int, error) }) map[string]interface{} {
	t.Helper()
	buf := new(bytes.Buffer)
	_, err := buf.ReadFrom(r)
	require.NoError(t, err)
	var m map[string]interface{}
	require.NoError(t, common.Unmarshal(buf.Bytes(), &m))
	return m
}

func TestBuildRequestBodySynthesizesContentFromPromptOnly(t *testing.T) {
	body := `{"model":"Doubao-Seedance-2.0","group":"default","prompt":"生成一段中国古风的打斗场景","duration":4,"resolution":"480p"}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "Doubao-Seedance-2.0"}

	reader, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.NoError(t, err)
	m := decodeBody(t, reader)

	// group must be stripped
	_, hasGroup := m["group"]
	assert.False(t, hasGroup)
	// prompt/images/image must be stripped
	_, hasPrompt := m["prompt"]
	assert.False(t, hasPrompt)

	// content must be synthesized with a single text item
	content, ok := m["content"].([]interface{})
	require.True(t, ok)
	require.Len(t, content, 1)
	textItem, ok := content[0].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "text", textItem["type"])
	assert.Equal(t, "生成一段中国古风的打斗场景", textItem["text"])

	assert.Equal(t, float64(4), m["duration"])
	assert.Equal(t, "480p", m["resolution"])
}

func TestBuildRequestBodySynthesizesContentFromPromptAndImages(t *testing.T) {
	body := `{"model":"Doubao-Seedance-2.0-fast","prompt":"一辆汽车乘风破浪","images":["https://a.example/1.jpg","https://a.example/2.jpg"],"duration":4}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "Doubao-Seedance-2.0-fast"}

	reader, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.NoError(t, err)
	m := decodeBody(t, reader)

	content, ok := m["content"].([]interface{})
	require.True(t, ok)
	require.Len(t, content, 3)

	first, ok := content[0].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "text", first["type"])

	for i := 1; i <= 2; i++ {
		img, ok := content[i].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "image_url", img["type"])
		assert.Equal(t, "reference_image", img["role"])
		_, ok = img["image_url"].(map[string]interface{})
		require.True(t, ok)
	}
	url1 := content[1].(map[string]interface{})["image_url"].(map[string]interface{})["url"]
	url2 := content[2].(map[string]interface{})["image_url"].(map[string]interface{})["url"]
	assert.Equal(t, "https://a.example/1.jpg", url1)
	assert.Equal(t, "https://a.example/2.jpg", url2)
}

func TestBuildRequestBodyPassesThroughExistingContent(t *testing.T) {
	body := `{"model":"Doubao-Seedance-2.0-fast","content":[
		{"type":"image_url","image_url":{"url":"https://a.example/first.jpg"},"role":"first_frame"},
		{"type":"text","text":"A cinematic reveal"},
		{"type":"image_url","image_url":{"url":"https://a.example/last.jpg"},"role":"last_frame"},
		{"type":"video_url","video_url":{"url":"https://a.example/ref.mp4"},"role":"reference_video"}
	],"duration":8,"resolution":"720p","ratio":"16:9","generate_audio":true}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "Doubao-Seedance-2.0-fast"}

	reader, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.NoError(t, err)
	m := decodeBody(t, reader)

	// content passes through unchanged (4 items with roles preserved)
	content, ok := m["content"].([]interface{})
	require.True(t, ok)
	require.Len(t, content, 4)

	first := content[0].(map[string]interface{})
	assert.Equal(t, "first_frame", first["role"])
	video := content[3].(map[string]interface{})
	assert.Equal(t, "video_url", video["type"])
	assert.Equal(t, "reference_video", video["role"])

	// other Seedance fields pass through
	assert.Equal(t, true, m["generate_audio"])
	assert.Equal(t, "16:9", m["ratio"])
}

func TestBuildSeedanceContentEmpty(t *testing.T) {
	assert.Empty(t, buildSeedanceContent(map[string]interface{}{}))
	assert.Empty(t, buildSeedanceContent(map[string]interface{}{"prompt": "   "}))
}

func TestParseTaskResultNativeVolcFormat(t *testing.T) {
	// 火山方舟原生格式:视频地址在 content.video_url,token 用量在 usage
	body := `{"id":"cgt-20260924","model":"Doubao-Seedance-2.0","status":"succeeded",` +
		`"content":{"video_url":"https://tos.example/native.mp4"},` +
		`"usage":{"completion_tokens":48400,"total_tokens":48400}}`

	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://tos.example/native.mp4", result.Url)
	assert.Equal(t, 48400, result.TotalTokens)
	assert.Equal(t, 48400, result.CompletionTokens)
}

func TestParseTaskResultFlatNewApiRelayFormat(t *testing.T) {
	// new-api 兼容中转的扁平格式:视频地址在顶层 url,无 usage
	// 回归用例:真实事故——适配器取不到顶层 url 导致结算拿不到视频地址,落入代理兜底
	body := `{"completed_at":1790222413,"created_at":1790222258,"id":"ptask-12473b8e",` +
		`"model":"doubao-seedance-2.0","progress":100,"status":"completed",` +
		`"url":"https://tos.example/flat.mp4"}`

	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://tos.example/flat.mp4", result.Url)
}

func TestParseTaskResultFlatWithTopLevelUsage(t *testing.T) {
	// 修复后 new-api 中转的扁平格式:顶层 url + 顶层 usage
	// 下游必须能同时拿到视频地址和 token 用量,否则轮询终态后无法差额结算
	body := `{"id":"task_abc","status":"completed","url":"https://tos.example/relay.mp4",` +
		`"usage":{"completion_tokens":50638,"total_tokens":50638}}`

	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://tos.example/relay.mp4", result.Url)
	assert.Equal(t, 50638, result.TotalTokens)
	assert.Equal(t, 50638, result.CompletionTokens)
}

func TestConvertToOpenAIVideoPassesUsageAndURL(t *testing.T) {
	// new-api 作为中转时的输出契约:必须透传 usage,下游才能按 token 重算并差额结算(多退少补)
	data := `{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://tos.example/native.mp4"},` +
		`"usage":{"completion_tokens":48400,"total_tokens":48400}}`
	task := &model.Task{
		TaskID:     "task_abc",
		Status:     model.TaskStatusSuccess,
		Data:       []byte(data),
		Properties: model.Properties{OriginModelName: "Doubao-Seedance-2.0"},
	}

	out, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
	require.NoError(t, err)

	var ov dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(out, &ov))
	require.NotNil(t, ov.Usage)
	assert.Equal(t, 48400, ov.Usage.TotalTokens)
	assert.Equal(t, 48400, ov.Usage.CompletionTokens)
	url, ok := ov.Metadata["url"].(string)
	require.True(t, ok)
	assert.Equal(t, "https://tos.example/native.mp4", url)
}

// setupVideoPriceSetting 载入视频分档单价配置，并在测试结束后恢复全局配置。
func setupVideoPriceSetting(t *testing.T, raw string) {
	t.Helper()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": raw,
	}))
}

func TestEstimateBillingPerSecondVideoPrice(t *testing.T) {
	setupVideoPriceSetting(t, `{"video-tier-model":{"mode":"per_second","prices":{"720p":0.02,"720p_video":0.05,"1080p":0.04,"1080p_video":0.1}}}`)

	body := `{"model":"video-tier-model","prompt":"海浪拍打礁石","resolution":"1080p","duration":8,` +
		`"content":[{"type":"text","text":"海浪拍打礁石"},{"type":"video_url","video_url":{"url":"https://a.example/ref.mp4"}}]}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 2}}

	ratios := adaptor.EstimateBilling(c, info)

	assert.Equal(t, map[string]float64{"seconds": 8}, ratios)
	assert.Equal(t, 0.1, info.PriceData.VideoPrice)
	assert.Equal(t, billing_setting.VideoBillingModePerSecond, info.PriceData.VideoPriceMode)
	assert.Equal(t, 0.1, info.PriceData.ModelPrice)
	assert.Equal(t, int(0.1*common.QuotaPerUnit*2), info.PriceData.Quota)
}

func TestEstimateBillingPerSecondFallsBackToDefaultResolution(t *testing.T) {
	setupVideoPriceSetting(t, `{"video-tier-model":{"mode":"per_second","prices":{"720p":0.02,"720p_video":0.05}}}`)

	// 未传 resolution 时按上游默认 720p 取价；未传 duration 时按默认秒数估算
	body := `{"model":"video-tier-model","content":[{"type":"text","text":"城市夜景"}]}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}

	ratios := adaptor.EstimateBilling(c, info)

	assert.Equal(t, map[string]float64{"seconds": float64(taskcommon.DefaultVideoSeconds)}, ratios)
	assert.Equal(t, 0.02, info.PriceData.VideoPrice)
}

func TestEstimateBillingPerTokenVideoPrice(t *testing.T) {
	setupVideoPriceSetting(t, `{"video-tier-model":{"mode":"per_token","prices":{"720p":2,"720p_video":4}}}`)

	body := `{"model":"video-tier-model","prompt":"城市夜景","resolution":"720p"}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{
		ModelPrice: -1,
		ModelRatio: 3,
		Quota:      12345,
		GroupRatioInfo: types.GroupRatioInfo{
			GroupRatio: 2,
		},
	}

	ratios := adaptor.EstimateBilling(c, info)

	expectedRatio := 2.0 / 1_000_000 * common.QuotaPerUnit
	assert.Empty(t, ratios)
	assert.Equal(t, 2.0, info.PriceData.VideoPrice)
	assert.Equal(t, billing_setting.VideoBillingModePerToken, info.PriceData.VideoPriceMode)
	assert.InDelta(t, expectedRatio, info.PriceData.ModelRatio, 1e-9)
	assert.Equal(t, int(expectedRatio/2*common.QuotaPerUnit*2), info.PriceData.Quota)
	assert.Equal(t, "720p", info.PriceData.VideoPriceTier)
}

func TestEstimateBillingReadsResolutionFromMetadata(t *testing.T) {
	setupVideoPriceSetting(t, `{"video-tier-model":{"mode":"per_second","prices":{"720p":0.02,"1080p":0.04}}}`)

	// relay 调用可能把参数放在 metadata 中：需按 1080p 档位取价，而不是默认 720p
	body := `{"model":"video-tier-model","prompt":"城市夜景","metadata":{"resolution":"1080p","duration":3}}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}

	ratios := adaptor.EstimateBilling(c, info)

	assert.Equal(t, map[string]float64{"seconds": 3}, ratios)
	assert.Equal(t, 0.04, info.PriceData.VideoPrice)
	assert.Equal(t, "1080p", info.PriceData.VideoPriceTier)
}

func TestEstimateBillingFallsBackToBaseBilling(t *testing.T) {
	setupVideoPriceSetting(t, `{}`)

	body := `{"model":"Doubao-Seedance-2.0","prompt":"城市夜景","resolution":"1080p","duration":5,` +
		`"content":[{"type":"video_url","video_url":{"url":"https://a.example/ref.mp4"}}]}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{UsePrice: true, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}

	// 未配置视频分档单价时按基础计费：不叠加任何分辨率/视频输入系数，仅按时长预扣
	ratios := adaptor.EstimateBilling(c, info)

	assert.Equal(t, map[string]float64{"seconds": 5}, ratios)
	assert.Zero(t, info.PriceData.VideoPrice)
	assert.Empty(t, info.PriceData.VideoPriceMode)
}

func TestEstimateBillingPerTokenFallbackKeepsBaseRatio(t *testing.T) {
	setupVideoPriceSetting(t, `{}`)

	body := `{"model":"Doubao-Seedance-2.0","prompt":"城市夜景","resolution":"1080p","duration":5}`
	c := setupTestContext(t, body)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{
		ModelPrice:     -1,
		ModelRatio:     3,
		Quota:          456,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}

	// 按 token 基础计费：无倍率叠加，完成后按 total_tokens × ModelRatio 结算
	ratios := adaptor.EstimateBilling(c, info)

	assert.Empty(t, ratios)
	assert.Zero(t, info.PriceData.VideoPrice)
	assert.Empty(t, info.PriceData.VideoPriceMode)
	assert.Equal(t, 3.0, info.PriceData.ModelRatio)
}

func TestAdjustBillingOnCompleteVideoPrice(t *testing.T) {
	const preConsumed = 7777

	tests := []struct {
		name           string
		context        *model.TaskBillingContext
		result         *relaycommon.TaskInfo
		expected       int
		expectedDetail string
	}{
		{
			name:     "per second uses upstream duration",
			context:  &model.TaskBillingContext{VideoPrice: 0.02, VideoPriceTier: "1080p_video", VideoPriceMode: billing_setting.VideoBillingModePerSecond, GroupRatio: 2},
			result:   &relaycommon.TaskInfo{Duration: 5},
			expected: int(math.Round(0.02 * 5 * common.QuotaPerUnit * 2)),
			// 结算日志内容需完整记录计费过程（金额单位：元），便于核对配置价与实际扣费
			expectedDetail: "视频分档计费[按秒] 档位=1080p_video 单价=0.0200元/秒 × 实际时长=5秒 = 0.1000元 × 分组倍率=2.00 = 0.2000元",
		},
		{
			name:           "per second keeps pre-consumed quota without duration",
			context:        &model.TaskBillingContext{VideoPrice: 0.02, VideoPriceTier: "1080p_video", VideoPriceMode: billing_setting.VideoBillingModePerSecond, GroupRatio: 2},
			result:         &relaycommon.TaskInfo{},
			expected:       preConsumed,
			expectedDetail: "视频分档计费[按秒] 档位=1080p_video 单价=0.0200元，上游未返回视频时长，保持预扣 0.0156元",
		},
		{
			name:           "per token uses upstream total tokens",
			context:        &model.TaskBillingContext{VideoPrice: 2, VideoPriceTier: "720p", VideoPriceMode: billing_setting.VideoBillingModePerToken, GroupRatio: 1},
			result:         &relaycommon.TaskInfo{TotalTokens: 1_000_000},
			expected:       int(math.Round(2.0 * common.QuotaPerUnit)),
			expectedDetail: "视频分档计费[按token] 档位=720p 单价=2.0000元/百万token × token=1000000 ÷ 1000000 = 2.0000元 × 分组倍率=1.00 = 2.0000元",
		},
		{
			name:           "per token keeps pre-consumed quota without tokens",
			context:        &model.TaskBillingContext{VideoPrice: 2, VideoPriceTier: "720p", VideoPriceMode: billing_setting.VideoBillingModePerToken, GroupRatio: 1},
			result:         &relaycommon.TaskInfo{},
			expected:       preConsumed,
			expectedDetail: "视频分档计费[按token] 档位=720p 单价=2.0000元，上游未返回 token 数，保持预扣 0.0156元",
		},
		{
			name:     "no video price falls back to framework settlement",
			context:  &model.TaskBillingContext{GroupRatio: 1},
			result:   &relaycommon.TaskInfo{Duration: 5, TotalTokens: 100},
			expected: 0,
		},
		{
			name:           "per token ignores duration",
			context:        &model.TaskBillingContext{VideoPrice: 2, VideoPriceTier: "720p", VideoPriceMode: billing_setting.VideoBillingModePerToken, GroupRatio: 1},
			result:         &relaycommon.TaskInfo{TotalTokens: 500_000, Duration: 99},
			expected:       int(math.Round(1.0 * common.QuotaPerUnit)),
			expectedDetail: "视频分档计费[按token] 档位=720p 单价=2.0000元/百万token × token=500000 ÷ 1000000 = 1.0000元 × 分组倍率=1.00 = 1.0000元",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := &model.Task{
				TaskID: "task_test",
				Quota:  preConsumed,
				PrivateData: model.TaskPrivateData{
					BillingContext: tt.context,
				},
			}
			assert.Equal(t, tt.expected, (&TaskAdaptor{}).AdjustBillingOnComplete(task, tt.result))
			assert.Equal(t, tt.expectedDetail, tt.result.BillingDetail)
		})
	}
}

func TestParseTaskResultKeepsUpstreamDuration(t *testing.T) {
	body := `{"id":"cgt-1","status":"succeeded","duration":8,` +
		`"content":{"video_url":"https://tos.example/v.mp4"},"usage":{"total_tokens":1000}}`

	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, 8, result.Duration)
}
