package controller

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func GetAllLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	username := c.Query("username")
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	requestId := c.Query("request_id")
	upstreamRequestId := c.Query("upstream_request_id")
	logs, total, err := model.GetAllLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), channel, group, requestId, upstreamRequestId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

func GetUserLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := c.GetInt("id")
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	group := c.Query("group")
	requestId := c.Query("request_id")
	upstreamRequestId := c.Query("upstream_request_id")
	logs, total, err := model.GetUserLogs(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), group, requestId, upstreamRequestId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

// Deprecated: SearchAllLogs 已废弃，前端未使用该接口。
func SearchAllLogs(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": "该接口已废弃",
	})
}

// Deprecated: SearchUserLogs 已废弃，前端未使用该接口。
func SearchUserLogs(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": "该接口已废弃",
	})
}

func GetLogByKey(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	if tokenId == 0 {
		c.JSON(200, gin.H{
			"success": false,
			"message": "无效的令牌",
		})
		return
	}
	logs, err := model.GetLogByTokenId(tokenId)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data":    logs,
	})
}

func GetLogsStat(c *gin.Context) {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	username := c.Query("username")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	stat, err := model.SumUsedQuota(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, "")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": stat.Quota,
			"rpm":   stat.Rpm,
			"tpm":   stat.Tpm,
		},
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	username := c.GetString("username")
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	quotaNum, err := model.SumUsedQuota(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, tokenName)
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": quotaNum.Quota,
			"rpm":   quotaNum.Rpm,
			"tpm":   quotaNum.Tpm,
			//"token": tokenNum,
		},
	})
	return
}

// DeleteHistoryLogs is the legacy synchronous log cleanup endpoint (DELETE /api/log/).
// It deletes directly instead of going through the async system task. It is kept only
// for the classic frontend; the default frontend uses POST /api/system-task/log-cleanup.
// TODO: remove this handler (and its route) once the classic frontend is removed.
func DeleteHistoryLogs(c *gin.Context) {
	targetTimestamp, _ := strconv.ParseInt(c.Query("target_timestamp"), 10, 64)
	if targetTimestamp == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "target timestamp is required",
		})
		return
	}
	count, err := model.DeleteOldLog(c.Request.Context(), targetTimestamp, 100)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
	return
}

const logExportLimit = 10000

var logExportTypeNames = map[int]string{
	model.LogTypeUnknown: "未知",
	model.LogTypeTopup:   "充值",
	model.LogTypeConsume: "消耗",
	model.LogTypeManage:  "管理",
	model.LogTypeSystem:  "系统",
	model.LogTypeError:   "错误",
	model.LogTypeRefund:  "退款",
	model.LogTypeLogin:   "登录",
}

// ExportAllLogs exports admin-visible logs matching the current filters as CSV.
func ExportAllLogs(c *gin.Context) {
	exportLogsCsv(c, true)
}

// ExportUserLogs exports the current user's logs matching the current filters as CSV.
func ExportUserLogs(c *gin.Context) {
	exportLogsCsv(c, false)
}

func exportLogsCsv(c *gin.Context, isAdmin bool) {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	group := c.Query("group")
	requestId := c.Query("request_id")
	upstreamRequestId := c.Query("upstream_request_id")

	var (
		logs  []*model.Log
		total int64
		err   error
	)
	if isAdmin {
		username := c.Query("username")
		channel, _ := strconv.Atoi(c.Query("channel"))
		logs, total, err = model.GetAllLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, 0, logExportLimit, channel, group, requestId, upstreamRequestId)
	} else {
		logs, total, err = model.GetUserLogs(c.GetInt("id"), logType, startTimestamp, endTimestamp, modelName, tokenName, 0, logExportLimit, group, requestId, upstreamRequestId)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	header := []string{"时间", "类型"}
	if isAdmin {
		header = append(header, "用户")
	}
	header = append(header, "令牌", "模型", "分组")
	if isAdmin {
		header = append(header, "渠道")
	}
	header = append(header,
		"输入 Token",
		"输出 Token",
		"缓存读取 Token",
		"缓存写入 Token",
		"费用 ",
		"耗时",
		"请求 ID",
		"IP",
	)

	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF") // UTF-8 BOM for Excel
	writer := csv.NewWriter(&buf)
	if err := writer.Write(header); err != nil {
		common.ApiError(c, err)
		return
	}

	for _, log := range logs {
		var other struct {
			CacheTokens           int `json:"cache_tokens"`
			CacheCreationTokens   int `json:"cache_creation_tokens"`
			CacheCreationTokens5m int `json:"cache_creation_tokens_5m"`
			CacheCreationTokens1h int `json:"cache_creation_tokens_1h"`
		}
		if log.Other != "" {
			_ = common.UnmarshalJsonStr(log.Other, &other)
		}
		cacheWriteTokens := other.CacheCreationTokens
		if other.CacheCreationTokens5m > 0 || other.CacheCreationTokens1h > 0 {
			cacheWriteTokens = other.CacheCreationTokens5m + other.CacheCreationTokens1h
		}

		typeName := logExportTypeNames[log.Type]
		if typeName == "" {
			typeName = logExportTypeNames[model.LogTypeUnknown]
		}
		row := []string{
			time.Unix(log.CreatedAt, 0).Format("2006-01-02 15:04:05"),
			typeName,
		}
		if isAdmin {
			row = append(row, log.Username)
		}
		row = append(row, log.TokenName, log.ModelName, log.Group)
		if isAdmin {
			row = append(row, log.ChannelName)
		}
		row = append(row,
			strconv.Itoa(log.PromptTokens),
			strconv.Itoa(log.CompletionTokens),
			strconv.Itoa(other.CacheTokens),
			strconv.Itoa(cacheWriteTokens),
			fmt.Sprintf("%.6f", float64(log.Quota)/common.QuotaPerUnit),
			strconv.Itoa(log.UseTime),
			log.RequestId,
			log.Ip,
		)
		if err := writer.Write(row); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		common.ApiError(c, err)
		return
	}

	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=usage-logs-%s.csv", time.Now().Format("20060102-150405")))
	c.Header("X-Export-Count", strconv.Itoa(len(logs)))
	if total > int64(len(logs)) {
		c.Header("X-Export-Truncated", "1")
	}
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}
