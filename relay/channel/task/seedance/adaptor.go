package seedance

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

// ============================
// Response structures
// ============================

// submitResponse 提交任务的响应。
// 上游返回扁平结构：{"id":"task_xxx","task_id":"task_xxx","object":"video",...}
type submitResponse struct {
	ID     string `json:"id"`
	TaskID string `json:"task_id"`
}

func (s *submitResponse) GetTaskID() string {
	if s.TaskID != "" {
		return s.TaskID
	}
	return s.ID
}

// fetchResponse 查询任务的完整响应。
// 上游也是一个 new-api 实例，返回数据有多层嵌套：
//
//	{"code":"success","data":{"status":"SUCCESS","data":{...真正任务数据...}}}
type fetchResponse struct {
	Code string `json:"code"`
	Data struct {
		TaskID    string     `json:"task_id"`
		Status    string     `json:"status"`
		ResultURL string     `json:"result_url"`
		Data      taskResult `json:"data"`
	} `json:"data"`
}

// taskResult 上游真正的任务数据（VolcEngine Seedance 的响应）
type taskResult struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Status  string `json:"status"`
	Content struct {
		VideoURL string `json:"video_url"`
	} `json:"content"`
	// URL 扁平格式的顶层视频地址:new-api 兼容中转(/v1/videos 响应)的 url 在顶层而非 content.video_url
	URL        string `json:"url"`
	Duration   int    `json:"duration"`
	Resolution string `json:"resolution"`
	Usage      struct {
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
}

// EstimateBilling 计费估算，统一根据模型配置计费：
//
// 管理员为模型配置了视频分档单价（分辨率 × 是否含视频输入）时，按分档单价计费：
//   - per_second：预扣 = 单价 × 请求时长，任务完成后按上游实际时长差额结算
//   - per_token：预扣按分档单价折算的倍率估算，完成后按上游实际 token 差额结算
//
// 未命中分档单价（未配置或该档位价格为 0）时按基础计费，不再叠加任何系数：
// ModelPrice（按次计费）模式：预扣 = 单价 × 秒数
// ModelRatio（按 token 计费）模式：预扣一半 ModelRatio，任务完成后框架按
// total_tokens × ModelRatio × GroupRatio 差额结算
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	resolution := resolveResolution(c)
	withVideo := hasVideoInput(c)

	if setting, ok := billing_setting.GetVideoPrice(info.OriginModelName); ok {
		lookupResolution := resolution
		if lookupResolution == "" {
			lookupResolution = defaultVideoResolution
		}
		// 单价为 0 或档位未配置时按基础计费
		if price, ok := setting.Price(lookupResolution, withVideo); ok && price > 0 {
			tierKey := billing_setting.VideoPriceKey(lookupResolution, withVideo)
			return taskcommon.ApplyVideoTierPrice(info, setting, tierKey, price, videoSeconds(c))
		}
	}

	ratios := map[string]float64{}
	if info.PriceData.UsePrice {
		ratios["seconds"] = float64(videoSeconds(c))
	}

	return ratios
}

// videoSeconds 返回请求的视频时长（秒），未指定时使用默认值。
func videoSeconds(c *gin.Context) int {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return taskcommon.DefaultVideoSeconds
	}
	if seconds := taskcommon.TaskRequestSeconds(req); seconds > 0 {
		return seconds
	}
	return taskcommon.DefaultVideoSeconds
}

// hasVideoInput 检查请求体的 content[] 中是否包含 video_url 类型的条目。
func hasVideoInput(c *gin.Context) bool {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	cachedBody, err := storage.Bytes()
	if err != nil {
		return false
	}
	var bodyMap map[string]interface{}
	if err := common.Unmarshal(cachedBody, &bodyMap); err != nil {
		return false
	}
	contentRaw, ok := bodyMap["content"]
	if !ok {
		return false
	}
	contentSlice, ok := contentRaw.([]interface{})
	if !ok {
		return false
	}
	for _, item := range contentSlice {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if itemMap["type"] == "video_url" {
			return true
		}
	}
	return false
}

// resolveResolution 从原始请求体中读取 resolution 字段。
// TaskSubmitReq 不含 resolution 字段，需从缓存 body 中解析。
// 兼容 relay 调用把参数放在 metadata 里的写法（metadata.resolution）。
func resolveResolution(c *gin.Context) string {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return ""
	}
	cachedBody, err := storage.Bytes()
	if err != nil {
		return ""
	}
	var bodyMap map[string]interface{}
	if err := common.Unmarshal(cachedBody, &bodyMap); err != nil {
		return ""
	}
	if res, ok := bodyMap["resolution"].(string); ok {
		if resolution := strings.TrimSpace(res); resolution != "" {
			return resolution
		}
	}
	metadata, ok := bodyMap["metadata"].(map[string]interface{})
	if !ok {
		return ""
	}
	if res, ok := metadata["resolution"].(string); ok {
		return strings.TrimSpace(res)
	}
	return ""
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	var req relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}

	if strings.TrimSpace(req.Model) == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("field model is required"), "invalid_request", http.StatusBadRequest)
	}

	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = extractPromptFromMetadata(req.Metadata)
	}
	req.Prompt = prompt

	if len(req.Images) == 0 {
		req.Images = extractImageURLsFromMetadata(req.Metadata)
	}

	info.Action = constant.TaskActionGenerate
	info.OriginModelName = req.Model
	c.Set("task_request", req)
	return nil
}

// extractPromptFromMetadata reads the prompt from a content[] array stored in
// metadata (the upstream "content" payload). Returns "" when no text item is found.
func extractPromptFromMetadata(metadata map[string]interface{}) string {
	if metadata == nil {
		return ""
	}
	contentRaw, ok := metadata["content"]
	if !ok {
		return ""
	}
	contentSlice, ok := contentRaw.([]interface{})
	if !ok {
		return ""
	}
	for _, item := range contentSlice {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if itemMap["type"] == "text" {
			if text, ok := itemMap["text"].(string); ok && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
		}
	}
	return ""
}

// extractImageURLsFromMetadata collects image URLs from a content[] array in
// metadata so that downstream HasImage() / billing logic works for i2v inputs.
func extractImageURLsFromMetadata(metadata map[string]interface{}) []string {
	if metadata == nil {
		return nil
	}
	contentRaw, ok := metadata["content"]
	if !ok {
		return nil
	}
	contentSlice, ok := contentRaw.([]interface{})
	if !ok {
		return nil
	}
	var images []string
	for _, item := range contentSlice {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if itemMap["type"] != "image_url" {
			continue
		}
		mediaURL, ok := itemMap["image_url"].(map[string]interface{})
		if !ok {
			continue
		}
		if url, ok := mediaURL["url"].(string); ok && url != "" {
			images = append(images, url)
		}
	}
	return images
}

// isVolcEngine 判断 Base URL 是否指向火山方舟官方 API。
func isVolcEngine(baseURL string) bool {
	return strings.Contains(baseURL, "volces.com") || strings.Contains(baseURL, "volcengine.com")
}

// isYSEngine 判断 Base URL 是否指向萤石 EZViz API。
func isYSEngine(baseURL string) bool {
	return strings.Contains(baseURL, "ezviz.com")
}

// isFZSEngine 判断 Base URL 是否指向蜂助手的 API。
func isFZSEngine(baseURL string) bool {
	return strings.Contains(baseURL, "phone580.com")
}

// submitPath 返回提交任务的 API 路径。
func submitPath(baseURL string) string {
	if isVolcEngine(baseURL) {
		return "/api/v3/contents/generations/tasks"
	}
	if isYSEngine(baseURL) {
		return "/api/v3/contents/generations/tasks"
	}
	if isFZSEngine(baseURL) {
		return "/api/v3/contents/generations/tasks"
	}
	return "/v1/video/generations"
}

// fetchPath 返回查询任务的 API 路径。
func fetchPath(baseURL, taskID string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	if isVolcEngine(baseURL) {
		return fmt.Sprintf("%s/api/v3/contents/generations/tasks/%s", baseURL, taskID)
	}
	if isYSEngine(baseURL) {
		return fmt.Sprintf("%s/api/v3/contents/generations/tasks/%s", baseURL, taskID)
	}
	if isFZSEngine(baseURL) {
		return fmt.Sprintf("%s/api/v3/contents/generations/tasks/%s", baseURL, taskID)
	}
	return fmt.Sprintf("%s/v1/video/generations/%s", baseURL, taskID)
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	baseURL := strings.TrimRight(a.baseURL, "/")
	url := fmt.Sprintf("%s%s", baseURL, submitPath(baseURL))
	common.SysLog(fmt.Sprintf("[seedance] submit request URL: %s", url))
	return url, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	common.SysLog(fmt.Sprintf("[seedance] submit request headers: %s", formatHeaders(req.Header)))
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, errors.Wrap(err, "get_request_body_failed")
	}
	cachedBody, err := storage.Bytes()
	if err != nil {
		return nil, errors.Wrap(err, "read_body_bytes_failed")
	}

	// Pass the upstream request body through as-is, only overriding the model
	// field when the channel has a model mapping configured.
	var bodyMap map[string]interface{}
	if err := common.Unmarshal(cachedBody, &bodyMap); err != nil {
		return nil, errors.Wrap(err, "unmarshal_request_body_failed")
	}

	// Strip internal fields that should not be forwarded to the upstream API.
	// "group" is a new-api routing field.
	delete(bodyMap, "group")

	// VolcEngine Seedance requires the "content" array; a bare "prompt" field
	// is rejected with 400. When the client does not send "content" (e.g.
	// text-only generation without reference images), synthesize it from the
	// top-level prompt/image fields. Requests that already carry "content"
	// (with roles like first_frame/last_frame/reference_image/reference_video)
	// are forwarded unchanged.
	if _, hasContent := bodyMap["content"]; !hasContent {
		if content := buildSeedanceContent(bodyMap); len(content) > 0 {
			bodyMap["content"] = content
		}
	}
	// "prompt"/"images"/"image" are new-api convenience fields, redundant once
	// the Seedance-style "content" array is present.
	delete(bodyMap, "prompt")
	delete(bodyMap, "images")
	delete(bodyMap, "image")

	if info.IsModelMapped {
		bodyMap["model"] = info.UpstreamModelName
	} else if modelStr, ok := bodyMap["model"].(string); ok && modelStr != "" {
		info.UpstreamModelName = modelStr
	}

	data, err := common.Marshal(bodyMap)
	if err != nil {
		return nil, errors.Wrap(err, "marshal_request_body_failed")
	}
	common.SysLog(fmt.Sprintf("[seedance] upstream request body: %s", string(data)))
	return bytes.NewReader(data), nil
}

// buildSeedanceContent 从顶层 prompt/images 字段构建 Seedance content 数组。
// 文本作为 {type:"text"} 条目，图片作为 {type:"image_url", role:"reference_image"} 条目。
func buildSeedanceContent(bodyMap map[string]interface{}) []map[string]interface{} {
	var content []map[string]interface{}
	if prompt, ok := bodyMap["prompt"].(string); ok && strings.TrimSpace(prompt) != "" {
		content = append(content, map[string]interface{}{
			"type": "text",
			"text": prompt,
		})
	}
	appendImage := func(url string) {
		if url == "" {
			return
		}
		content = append(content, map[string]interface{}{
			"type":      "image_url",
			"image_url": map[string]interface{}{"url": url},
			"role":      "reference_image",
		})
	}
	if images, ok := bodyMap["images"].([]interface{}); ok {
		for _, img := range images {
			if url, ok := img.(string); ok {
				appendImage(url)
			}
		}
	}
	if image, ok := bodyMap["image"].(string); ok {
		appendImage(image)
	}
	return content
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	common.SysLog(fmt.Sprintf("[seedance] submit response body: %s", strings.TrimSpace(string(responseBody))))

	if resp.StatusCode != http.StatusOK {
		taskErr = service.TaskErrorWrapper(
			fmt.Errorf("upstream returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(responseBody))),
			"upstream_error",
			resp.StatusCode,
		)
		return
	}

	var dResp submitResponse
	if err := common.Unmarshal(responseBody, &dResp); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	upstreamTaskID := dResp.GetTaskID()
	if upstreamTaskID == "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty in upstream response, body: %s", strings.TrimSpace(string(responseBody))), "invalid_response", http.StatusInternalServerError)
		return
	}

	ov := dto.NewOpenAIVideo()
	ov.ID = info.PublicTaskID
	ov.TaskID = info.PublicTaskID
	ov.CreatedAt = time.Now().Unix()
	ov.Model = info.OriginModelName

	c.JSON(http.StatusOK, ov)
	return upstreamTaskID, responseBody, nil
}

func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}

	uri := fetchPath(baseUrl, taskID)
	common.SysLog(fmt.Sprintf("[seedance] fetch request URL: %s", uri))

	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	common.SysLog(fmt.Sprintf("[seedance] fetch request headers: %s", formatHeaders(req.Header)))

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

// formatHeaders 将 http.Header 格式化为可读字符串，敏感的 Authorization 值做脱敏处理。
func formatHeaders(h http.Header) string {
	var sb strings.Builder
	for k, vs := range h {
		for _, v := range vs {
			if k == "Authorization" && len(v) > 12 {
				v = v[:12] + "******"
			}
			sb.WriteString(fmt.Sprintf("%s: %s; ", k, v))
		}
	}
	return sb.String()
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	common.SysLog(fmt.Sprintf("[seedance] fetch response body: %s", strings.TrimSpace(string(respBody))))

	inner, err := extractTaskResult(respBody)
	if err != nil {
		common.SysLog(fmt.Sprintf("[seedance] extractTaskResult failed: %s", err.Error()))
		return nil, err
	}

	common.SysLog(fmt.Sprintf("[seedance] extracted task: id=%s, status=%s, total_tokens=%d, completion_tokens=%d, video_url=%s",
		inner.ID, inner.Status, inner.Usage.TotalTokens, inner.Usage.CompletionTokens, inner.Content.VideoURL))

	result := relaycommon.TaskInfo{Code: 0}

	switch strings.ToLower(inner.Status) {
	case "queued", "pending":
		result.Status = model.TaskStatusQueued
		result.Progress = "10%"
	case "processing", "running":
		result.Status = model.TaskStatusInProgress
		result.Progress = "50%"
	case "succeeded", "completed", "success":
		result.Status = model.TaskStatusSuccess
		result.Progress = "100%"
		result.Url = inner.Content.VideoURL
		if result.Url == "" {
			// new-api 兼容中转的扁平格式:视频地址在顶层 url
			result.Url = inner.URL
		}
		result.CompletionTokens = inner.Usage.CompletionTokens
		result.TotalTokens = inner.Usage.TotalTokens
		result.Duration = inner.Duration
	case "failed":
		result.Status = model.TaskStatusFailure
		result.Progress = "100%"
		result.Reason = inner.Error.Message
		if result.Reason == "" {
			result.Reason = inner.Error.Code
		}
	default:
		result.Status = model.TaskStatusInProgress
		result.Progress = "30%"
	}

	return &result, nil
}

// extractTaskResult 从响应体中提取真正的任务数据。
// 支持三种格式：
//  1. 火山方舟原生（扁平）：{"id":"cgt-xxx","status":"succeeded","usage":{...}}
//  2. new-api 中转（2层嵌套）：{"code":"success","data":{"status":"SUCCESS","data":{...}}}
//  3. 三方中转（3层嵌套）：{"code":"success","data":{"data":{"data":{...}}}}
//
// 递归向下查找含有 usage 字段的最深层对象。
func extractTaskResult(respBody []byte) (taskResult, error) {
	var raw map[string]interface{}
	if err := common.Unmarshal(respBody, &raw); err != nil {
		return taskResult{}, errors.Wrap(err, "unmarshal task result failed")
	}

	deepest := findDeepestTaskData(raw)
	if deepest == nil {
		return taskResult{}, errors.New("task data not found in response")
	}

	dataBytes, err := common.Marshal(deepest)
	if err != nil {
		return taskResult{}, errors.Wrap(err, "marshal task data failed")
	}

	var tr taskResult
	if err := common.Unmarshal(dataBytes, &tr); err != nil {
		return taskResult{}, errors.Wrap(err, "unmarshal task data failed")
	}
	return tr, nil
}

// findDeepestTaskData 递归查找任务数据：
// 优先查找含有 usage 字段的对象（成功状态的最终数据）；
// 如果没有找到，回退到查找同时含有 id 和 status 字段的对象（running/queued 状态没有 usage）。
// 支持三种嵌套格式：
//  1. 火山方舟原生（扁平）：{"id":"cgt-xxx","status":"succeeded","usage":{...}}
//  2. new-api 中转（2层嵌套）：{"code":"success","data":{"status":"SUCCESS","data":{...}}}
//  3. 三方中转（3层嵌套）：{"code":"success","data":{"data":{"data":{...}}}}
func findDeepestTaskData(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}

	// 第一优先：含有 usage 字段的对象
	if _, hasUsage := m["usage"]; hasUsage {
		return m
	}

	// 递归查找 data 子字段
	for key, val := range m {
		if key == "data" {
			if subMap, ok := val.(map[string]interface{}); ok {
				if result := findDeepestTaskData(subMap); result != nil {
					return result
				}
			}
		}
	}

	// 回退：顶层对象同时有 id 和 status，认为是原生任务数据（running/queued 状态无 usage）
	_, hasID := m["id"]
	_, hasStatus := m["status"]
	if hasID && hasStatus {
		return m
	}

	return nil
}

// AdjustBillingOnComplete 视频分档单价生效时，按上游实际时长 / token 计算最终额度；
// 未配置分档单价时返回 0，由框架回退到原有的 token 倍率结算路径。
func (a *TaskAdaptor) AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int {
	return taskcommon.VideoTierQuotaOnComplete(task, taskResult)
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(originTask *model.Task) ([]byte, error) {
	inner, err := extractTaskResult(originTask.Data)
	if err != nil {
		return nil, errors.Wrap(err, "unmarshal seedance task data failed")
	}

	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = originTask.TaskID
	openAIVideo.TaskID = originTask.TaskID
	openAIVideo.Status = originTask.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(originTask.Progress)
	videoURL := inner.Content.VideoURL
	if videoURL == "" {
		// new-api 兼容中转的扁平格式:视频地址在顶层 url
		videoURL = inner.URL
	}
	openAIVideo.SetMetadata("url", videoURL)
	if inner.Usage.TotalTokens > 0 || inner.Usage.CompletionTokens > 0 {
		// 透传 token 用量:下游 new-api 轮询拿到 usage 后才能按 token 重算并差额结算(多退少补)
		openAIVideo.Usage = &dto.OpenAIVideoUsage{
			CompletionTokens: inner.Usage.CompletionTokens,
			TotalTokens:      inner.Usage.TotalTokens,
		}
	}
	openAIVideo.CreatedAt = originTask.CreatedAt
	openAIVideo.CompletedAt = originTask.UpdatedAt
	openAIVideo.Model = originTask.Properties.OriginModelName

	if strings.ToLower(inner.Status) == "failed" {
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: inner.Error.Message,
			Code:    inner.Error.Code,
		}
	}

	return common.Marshal(openAIVideo)
}
