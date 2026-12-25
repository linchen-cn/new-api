package taskcommon

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

// DefaultVideoSeconds 请求未指定时长时的估算秒数。
const DefaultVideoSeconds = 4

// TaskRequestSeconds 请求的视频时长（秒）。
// 优先级：顶层 duration > 顶层 seconds > metadata.duration，未指定时返回 0。
func TaskRequestSeconds(req relaycommon.TaskSubmitReq) int {
	if req.Duration > 0 {
		return req.Duration
	}
	if sec, _ := strconv.Atoi(strings.TrimSpace(req.Seconds)); sec > 0 {
		return sec
	}
	if req.Metadata != nil {
		switch value := req.Metadata["duration"].(type) {
		case float64:
			return int(value)
		case int:
			return value
		case string:
			if sec, _ := strconv.Atoi(strings.TrimSpace(value)); sec > 0 {
				return sec
			}
		}
	}
	return 0
}

// ApplyVideoTierPrice 使用管理员配置的视频分档单价替换默认系数计费，并记录单价快照：
//   - per_second：基础额度 = 单价 × 分组倍率，返回 seconds 倍率供框架叠加
//     （预扣 = 单价 × 时长；任务完成后由 AdjustBillingOnComplete 按实际时长差额结算）
//   - per_token：基础额度按分档单价折算的模型倍率估算，不返回倍率
//     （完成时按上游返回的 token 差额结算）
//
// tierKey 为命中的档位（如 1080p / 1080p_video），随单价一起快照，便于结算日志回溯。
func ApplyVideoTierPrice(info *relaycommon.RelayInfo, setting billing_setting.VideoPriceSetting, tierKey string, price float64, seconds int) map[string]float64 {
	groupRatio := info.PriceData.GroupRatioInfo.GroupRatio
	info.PriceData.VideoPrice = price
	info.PriceData.VideoPriceTier = tierKey

	if setting.Mode == billing_setting.VideoBillingModePerToken {
		modelRatio := price / 1_000_000 * common.QuotaPerUnit
		info.PriceData.ModelPrice = -1
		info.PriceData.ModelRatio = modelRatio
		info.PriceData.Quota = int(modelRatio / 2 * common.QuotaPerUnit * groupRatio)
		info.PriceData.VideoPriceMode = billing_setting.VideoBillingModePerToken
		return nil
	}

	info.PriceData.ModelPrice = price
	info.PriceData.Quota = int(price * common.QuotaPerUnit * groupRatio)
	info.PriceData.VideoPriceMode = billing_setting.VideoBillingModePerSecond
	if seconds <= 0 {
		seconds = DefaultVideoSeconds
	}
	return map[string]float64{"seconds": float64(seconds)}
}

// VideoTierQuotaOnComplete 视频分档单价生效时，按上游实际时长 / token 计算最终额度：
//   - per_second：按任务实际时长（秒）× 单价
//   - per_token：按上游返回的 total_tokens × 单价（元/百万 token）
//
// 上游没返回时长或 token 时保持预扣额度不变。未配置分档单价时返回 0，
// 由框架回退到原有的 token 倍率结算路径。计算过程写入 taskResult.BillingDetail，
// 由差额结算记录到退款/补扣日志内容中；日志统一用金额（元）表示，
// 金额 = 额度 / QuotaPerUnit，与配置单价的单位一致。
func VideoTierQuotaOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int {
	bc := task.PrivateData.BillingContext
	if bc == nil || bc.VideoPrice <= 0 {
		return 0
	}

	var amount float64
	switch bc.VideoPriceMode {
	case billing_setting.VideoBillingModePerToken:
		if taskResult.TotalTokens <= 0 {
			taskResult.BillingDetail = videoTierKeepPreConsumeDetail(bc, task.Quota, "上游未返回 token 数")
			return task.Quota
		}
		amount = float64(taskResult.TotalTokens) * bc.VideoPrice / 1_000_000
		taskResult.BillingDetail = fmt.Sprintf(
			"视频分档计费[按token] 档位=%s 单价=%.4f元/百万token × token=%d ÷ 1000000 = %.4f元 × 分组倍率=%.2f = %.4f元",
			bc.VideoPriceTier, bc.VideoPrice, taskResult.TotalTokens, amount, bc.GroupRatio, amount*bc.GroupRatio,
		)
	case billing_setting.VideoBillingModePerSecond:
		if taskResult.Duration <= 0 {
			taskResult.BillingDetail = videoTierKeepPreConsumeDetail(bc, task.Quota, "上游未返回视频时长")
			return task.Quota
		}
		amount = float64(taskResult.Duration) * bc.VideoPrice
		taskResult.BillingDetail = fmt.Sprintf(
			"视频分档计费[按秒] 档位=%s 单价=%.4f元/秒 × 实际时长=%d秒 = %.4f元 × 分组倍率=%.2f = %.4f元",
			bc.VideoPriceTier, bc.VideoPrice, taskResult.Duration, amount, bc.GroupRatio, amount*bc.GroupRatio,
		)
	default:
		return 0
	}

	return int(math.Round(amount * bc.GroupRatio * common.QuotaPerUnit))
}

// videoTierKeepPreConsumeDetail 说明无法按实际用量结算、保持预扣额度的原因。
func videoTierKeepPreConsumeDetail(bc *model.TaskBillingContext, preConsumedQuota int, reason string) string {
	modeLabel := "按秒"
	if bc.VideoPriceMode == billing_setting.VideoBillingModePerToken {
		modeLabel = "按token"
	}
	return fmt.Sprintf(
		"视频分档计费[%s] 档位=%s 单价=%.4f元，%s，保持预扣 %.4f元",
		modeLabel, bc.VideoPriceTier, bc.VideoPrice, reason, float64(preConsumedQuota)/common.QuotaPerUnit,
	)
}
