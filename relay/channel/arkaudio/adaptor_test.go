package arkaudio

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRelayInfo() *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		RelayMode: constant.RelayModeAudioSpeech,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "doubao-seed-audio-1-5-261128",
		},
	}
	info.SetEstimatePromptTokens(10)
	return info
}

func TestConvertAudioRequest(t *testing.T) {
	tests := []struct {
		name        string
		request     dto.AudioRequest
		wantErr     bool
		wantBody    map[string]any
		wantNotKeys []string
		wantRole    string
	}{
		{
			name: "simple text to audio",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Input: "你好，世界",
			},
			wantBody: map[string]any{
				"model": "doubao-seed-audio-1-5-261128",
				"content": []any{
					map[string]any{"type": "text", "text": "你好，世界"},
				},
			},
			wantNotKeys: []string{"output_format"},
		},
		{
			name: "response format opus maps to ogg_opus",
			request: dto.AudioRequest{
				Model:          "doubao-seed-audio-1-5",
				Input:          "hello",
				ResponseFormat: "opus",
			},
			wantBody: map[string]any{
				"model":         "doubao-seed-audio-1-5-261128",
				"output_format": "ogg_opus",
			},
		},
		{
			name: "native ark_request passthrough keeps complex fields and forces model",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{
					"ark_request": {
						"model": "client-specified-model",
						"content": [
							{"type": "audio_url", "audio_url": {"url": "https://example.com/ref.wav"}}
						],
						"dubbing_config": {"enabled": true, "target_lang": "en"},
						"include": ["subtitles"]
					}
				}`),
			},
			wantBody: map[string]any{
				"model": "doubao-seed-audio-1-5-261128",
				"content": []any{
					map[string]any{
						"type":      "audio_url",
						"audio_url": map[string]any{"url": "https://example.com/ref.wav"},
					},
				},
				"dubbing_config": map[string]any{
					"enabled":     true,
					"target_lang": "en",
				},
				"include": []any{"subtitles"},
			},
		},
		{
			name:    "empty input without ark_request is rejected",
			request: dto.AudioRequest{Model: "doubao-seed-audio-1-5"},
			wantErr: true,
		},
		{
			name: "dubbing_video role detected",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"video_url","role":"dubbing_video","video_url":{"url":"https://example.com/v.mp4"}},{"type":"text","text":"translate"}]}}`),
			},
			wantRole: "dubbing_video",
		},
		{
			name: "reference_video role detected, reference_audio ignored",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"video_url","role":"reference_video"},{"type":"audio_url","role":"reference_audio"},{"type":"text","text":"hello"}]}}`),
			},
			wantRole: "reference_video",
		},
		{
			name: "separate_audio role detected",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"audio_url","role":"separate_audio"}]}}`),
			},
			wantRole: "separate_audio",
		},
		{
			name: "separate_audio outranks reference_video",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"video_url","role":"reference_video"},{"type":"audio_url","role":"separate_audio"}]}}`),
			},
			wantRole: "separate_audio",
		},
		{
			name: "dubbing_video outranks separate_audio and reference_video regardless of order",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"audio_url","role":"separate_audio"},{"type":"video_url","role":"dubbing_video"},{"type":"video_url","role":"reference_video"}]}}`),
			},
			wantRole: "dubbing_video",
		},
		{
			name: "non-billing roles fall back to default",
			request: dto.AudioRequest{
				Model: "doubao-seed-audio-1-5",
				Metadata: json.RawMessage(`{"ark_request":{"content":[{"type":"audio_url","role":"reference_audio"},{"type":"image_url","role":"reference_image"}]}}`),
			},
			wantRole: "",
		},
	}

	adaptor := &Adaptor{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := newTestRelayInfo()
			reader, err := adaptor.ConvertAudioRequest(nil, info, tt.request)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, reader)
			assert.Equal(t, tt.wantRole, info.PriceData.SecondPriceRole)

			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			var got map[string]any
			require.NoError(t, common.Unmarshal(body, &got))
			for key, want := range tt.wantBody {
				assert.Equal(t, want, got[key], "field %s", key)
			}
			for _, key := range tt.wantNotKeys {
				assert.NotContains(t, got, key)
			}
		})
	}
}

func TestDoResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("passes body through and extracts duration_ms for billing", func(t *testing.T) {
		upstreamBody := `{"id":"task_1","model":"doubao-seed-audio-1-5-261128","content":{"audios":[{"url":"https://example.com/a.mp3"}]},"usage":{"duration_ms":25080,"final_duration_ms":24990}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(upstreamBody)),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)

		usageAny, apiErr := (&Adaptor{}).DoResponse(c, resp, newTestRelayInfo())
		require.Nil(t, apiErr)
		usage, ok := usageAny.(*dto.Usage)
		require.True(t, ok)
		require.NotNil(t, usage.DurationMs)
		assert.Equal(t, float64(25080), *usage.DurationMs)
		assert.Equal(t, 10, usage.PromptTokens)
		assert.Equal(t, upstreamBody, w.Body.String())
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	})

	t.Run("upstream error field becomes an API error", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"InvalidParameter","message":"bad content"}}`)),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)

		_, apiErr := (&Adaptor{}).DoResponse(c, resp, newTestRelayInfo())
		require.NotNil(t, apiErr)
		assert.Contains(t, apiErr.Error(), "bad content")
	})
}
