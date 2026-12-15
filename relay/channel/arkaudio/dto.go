package arkaudio

// ArkAudioRequest 简单文生音频路径的请求体。
// 复杂任务（参考音频/图片/视频、声音分轨、影视翻配）通过 metadata.ark_request
// 携带完整的方舟原生请求体，不经过此结构体。
type ArkAudioRequest struct {
	Model        string                `json:"model"`
	Content      []ArkAudioContentItem `json:"content"`
	OutputFormat string                `json:"output_format,omitempty"`
}

type ArkAudioContentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type ArkAudioUsage struct {
	DurationMs      *float64 `json:"duration_ms"`
	FinalDurationMs *float64 `json:"final_duration_ms"`
}

type ArkAudioError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ArkAudioResponse 仅解析计费与错误检测所需字段，响应体原样透传给客户端。
type ArkAudioResponse struct {
	Usage *ArkAudioUsage `json:"usage"`
	Error *ArkAudioError `json:"error"`
}
