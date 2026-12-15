package arkaudio

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	channelconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	baseUrl := info.ChannelBaseUrl
	if baseUrl == "" {
		baseUrl = channelconstant.ChannelBaseURLs[channelconstant.ChannelTypeArkAudio]
	}
	return fmt.Sprintf("%s/api/v3/contents/generations", baseUrl), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	req.Set("Content-Type", "application/json")
	req.Set("Authorization", "Bearer "+info.ApiKey)
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	return nil, errors.New("ark audio channel only supports audio speech requests")
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support rerank requests")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support embedding requests")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support image requests")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support responses requests")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support claude requests")
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	return nil, errors.New("ark audio channel does not support gemini requests")
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	if info.RelayMode != constant.RelayModeAudioSpeech {
		return nil, errors.New("unsupported audio relay mode")
	}

	// 计费 role：空串为默认文生音频；重试时同一 info 复用，先重置
	info.PriceData.SecondPriceRole = ""

	// metadata.ark_request 携带完整的方舟原生请求体（参考音频/视频、分轨、翻配等），
	// 原样透传，仅强制 model 为渠道路由后的上游模型名。
	if len(request.Metadata) > 0 {
		var metadataMap map[string]any
		if err := common.Unmarshal(request.Metadata, &metadataMap); err != nil {
			return nil, fmt.Errorf("failed to parse metadata: %w", err)
		}
		if nativeValue, ok := metadataMap["ark_request"]; ok {
			nativeReq, ok := nativeValue.(map[string]any)
			if !ok {
				return nil, errors.New("metadata.ark_request must be a JSON object")
			}
			nativeReq["model"] = info.UpstreamModelName

			// 按 content.role 识别计费任务类型，多项并存时取优先级最高者：
			// 视频翻配 dubbing_video > 音频分轨 separate_audio > 视频配音 reference_video
			rolePriority := map[string]int{
				"dubbing_video":   3,
				"separate_audio":  2,
				"reference_video": 1,
			}
			bestPriority := 0
			if items, ok := nativeReq["content"].([]any); ok {
				for _, item := range items {
					contentItem, ok := item.(map[string]any)
					if !ok {
						continue
					}
					role, _ := contentItem["role"].(string)
					if p := rolePriority[role]; p > bestPriority {
						bestPriority = p
						info.PriceData.SecondPriceRole = role
					}
				}
			}

			jsonData, err := common.Marshal(nativeReq)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal ark_request: %w", err)
			}
			return bytes.NewReader(jsonData), nil
		}
	}

	if strings.TrimSpace(request.Input) == "" {
		return nil, errors.New("input is required, or pass the full Ark request body via metadata.ark_request")
	}

	arkReq := ArkAudioRequest{
		Model: info.UpstreamModelName,
		Content: []ArkAudioContentItem{
			{Type: "text", Text: request.Input},
		},
	}
	if request.ResponseFormat != "" {
		arkReq.OutputFormat = request.ResponseFormat
		if request.ResponseFormat == "opus" {
			arkReq.OutputFormat = "ogg_opus"
		}
	}

	jsonData, err := common.Marshal(arkReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal ark audio request: %w", err)
	}
	return bytes.NewReader(jsonData), nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, types.NewOpenAIError(readErr, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	defer resp.Body.Close()

	var arkResp ArkAudioResponse
	if jsonErr := common.Unmarshal(body, &arkResp); jsonErr != nil {
		return nil, types.NewOpenAIError(
			fmt.Errorf("failed to decode ark audio response: %w, body: %s", jsonErr, string(body)),
			types.ErrorCodeBadResponseBody,
			http.StatusInternalServerError,
		)
	}
	if arkResp.Error != nil && arkResp.Error.Message != "" {
		return nil, types.NewOpenAIError(
			fmt.Errorf("ark audio error: %s (%s)", arkResp.Error.Message, arkResp.Error.Code),
			types.ErrorCodeBadResponse,
			http.StatusInternalServerError,
		)
	}

	// 方舟返回 JSON 产物（音频 URL、字幕、视频、usage），原样透传给客户端
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, writeErr := c.Writer.Write(body); writeErr != nil {
		return nil, types.NewOpenAIError(writeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	resultUsage := &dto.Usage{
		PromptTokens: info.GetEstimatePromptTokens(),
	}
	resultUsage.TotalTokens = resultUsage.PromptTokens
	if arkResp.Usage != nil {
		resultUsage.DurationMs = arkResp.Usage.DurationMs
	}
	return resultUsage, nil
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
