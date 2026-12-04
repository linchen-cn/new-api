package controller

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/smartwalle/alipay/v3"
)

// 支付宝直连支付渠道：与易支付聚合的 "alipay" 相互独立
const (
	alipayChannelQR   = "qr"   // 当面付扫码（alipay.trade.precreate）
	alipayChannelPage = "page" // 电脑网站支付（alipay.trade.page.pay）
	alipayChannelWap  = "wap"  // 手机网站支付（alipay.trade.wap.pay）
)

const alipayOrderTimeoutExpress = "15m"

type AlipayPayRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
	Channel       string `json:"channel"` // qr | page | wap，缺省 qr
}

type AlipayQueryRequest struct {
	TradeNo string `json:"trade_no"`
}

// getAlipayClient 构建支付宝客户端（公钥模式），配置缺失时返回 nil
func getAlipayClient() *alipay.Client {
	if setting.AlipayAppId == "" || setting.AlipayPrivateKey == "" || setting.AlipayPublicKey == "" {
		return nil
	}
	gateway := setting.AlipayGatewayUrl
	if gateway == "" {
		gateway = setting.AlipayDefaultGatewayUrl
	}
	production := true
	if strings.Contains(gateway, "sandbox") {
		production = false
	}
	client, err := alipay.New(setting.AlipayAppId, setting.AlipayPrivateKey, production, alipay.WithProductionGateway(gateway))
	if err != nil {
		return nil
	}
	if err = client.LoadAliPayPublicKey(setting.AlipayPublicKey); err != nil {
		return nil
	}
	return client
}

// extractAlipayError 从 SDK 响应中提炼可展示给用户的错误描述。
// 所有 alipay.*Rsp 都匿名字段嵌入 alipay.Error（含 Code/SubCode/SubMsg 和 Error() 方法），
// 因此可通过 Error() 方法取得形如 "40003 - 应用未上线" 的可读信息。
func extractAlipayError(rsp any, err error) string {
	if err != nil {
		return err.Error()
	}
	type hasError interface {
		Error() string
	}
	if r, ok := rsp.(hasError); ok {
		if msg := r.Error(); msg != "" {
			return msg
		}
	}
	return "拉起支付失败"
}

func getAlipayMinTopup() int64 {
	minTopup := setting.AlipayMinTopUp
	if minTopup < operation_setting.MinTopUp {
		minTopup = operation_setting.MinTopUp
	}
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		minTopup = minTopup * int(common.QuotaPerUnit)
	}
	return int64(minTopup)
}

func getAlipayNotifyUrl() string {
	if setting.AlipayNotifyUrl != "" {
		return setting.AlipayNotifyUrl
	}
	return service.GetCallbackAddress() + "/api/user/alipay/notify"
}

func RequestAlipayPay(c *gin.Context) {
	var req AlipayPayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	if req.Amount < getAlipayMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getAlipayMinTopup())})
		return
	}

	id := c.GetInt("id")
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "获取用户分组失败"})
		return
	}
	payMoney := getPayMoney(req.Amount, group)
	if payMoney < 0.01 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}

	client := getAlipayClient()
	if client == nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "当前管理员未配置支付信息"})
		return
	}

	channel := req.Channel
	if channel == "" {
		channel = alipayChannelQR
	}
	if channel != alipayChannelQR && channel != alipayChannelPage && channel != alipayChannelWap {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "不支持的支付渠道"})
		return
	}

	tradeNo := fmt.Sprintf("USR%dNO%s%d", id, common.GetRandomString(6), time.Now().Unix())
	trade := alipay.Trade{
		NotifyURL:      getAlipayNotifyUrl(),
		Subject:        fmt.Sprintf("TUC%d", req.Amount),
		OutTradeNo:     tradeNo,
		TotalAmount:    strconv.FormatFloat(payMoney, 'f', 2, 64),
		TimeoutExpress: alipayOrderTimeoutExpress,
	}

	ctx := c.Request.Context()
	var qrCode string
	var payLink string
	if channel == alipayChannelQR {
		preCreateTrade := trade
		preCreateTrade.ProductCode = "FACE_TO_FACE_PAYMENT"
		rsp, err := client.TradePreCreate(ctx, alipay.TradePreCreate{Trade: preCreateTrade})
		if err != nil || rsp == nil || !rsp.IsSuccess() {
			errMsg := extractAlipayError(rsp, err)
			logger.LogError(ctx, fmt.Sprintf("支付宝 创建当面付扫码订单失败 user_id=%d trade_no=%s amount=%d money=%.2f err=%v rsp=%v", id, tradeNo, req.Amount, payMoney, err, rsp))
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": errMsg})
			return
		}
		qrCode = rsp.QRCode
	} else {
		payTrade := trade
		payTrade.ReturnURL = paymentReturnPath("/wallet")
		var payURL *url.URL
		var payErr error
		if channel == alipayChannelPage {
			payTrade.ProductCode = "FAST_INSTANT_TRADE_PAY"
			payURL, payErr = client.TradePagePay(alipay.TradePagePay{Trade: payTrade})
		} else {
			payTrade.ProductCode = "QUICK_WAP_WAY"
			payURL, payErr = client.TradeWapPay(alipay.TradeWapPay{Trade: payTrade})
		}
		if payErr != nil || payURL == nil {
			logger.LogError(ctx, fmt.Sprintf("支付宝 创建支付页面订单失败 user_id=%d trade_no=%s amount=%d money=%.2f channel=%s err=%v", id, tradeNo, req.Amount, payMoney, channel, payErr))
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": extractAlipayError(nil, payErr)})
			return
		}
		payLink = payURL.String()
	}

	amount := req.Amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		amount = int64(decimal.NewFromInt(req.Amount).Div(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart())
	}
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          amount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   model.PaymentMethodAlipay,
		PaymentProvider: model.PaymentProviderAlipay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if err = topUp.Insert(); err != nil {
		logger.LogError(ctx, fmt.Sprintf("支付宝 创建充值订单失败 user_id=%d trade_no=%s amount=%d error=%q", id, tradeNo, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "创建订单失败"})
		return
	}

	logger.LogInfo(ctx, fmt.Sprintf("支付宝 充值订单创建成功 user_id=%d trade_no=%s amount=%d money=%.2f channel=%s", id, tradeNo, req.Amount, payMoney, channel))
	data := gin.H{
		"pay_type": channel,
		"trade_no": tradeNo,
		"money":    payMoney,
	}
	if qrCode != "" {
		data["qr_code"] = qrCode
	}
	if payLink != "" {
		data["pay_link"] = payLink
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": data})
}

// RequestAlipayQuery 用户主动查单：调 alipay.trade.query 兜底确认并幂等入账
func RequestAlipayQuery(c *gin.Context) {
	var req AlipayQueryRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}

	userId := c.GetInt("id")
	topUp := model.GetTopUpByTradeNo(req.TradeNo)
	if topUp == nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}
	if topUp.UserId != userId {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}
	if topUp.PaymentProvider != model.PaymentProviderAlipay {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付方式不匹配"})
		return
	}

	ctx := c.Request.Context()
	if topUp.Status == common.TopUpStatusPending {
		client := getAlipayClient()
		if client == nil {
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "当前管理员未配置支付信息"})
			return
		}
		rsp, err := client.TradeQuery(ctx, alipay.TradeQuery{OutTradeNo: req.TradeNo})
		if err == nil && rsp.IsSuccess() {
			LockOrder(req.TradeNo)
			if rsp.TradeStatus == alipay.TradeStatusSuccess || rsp.TradeStatus == alipay.TradeStatusFinished {
				if err = model.RechargeAlipay(req.TradeNo, c.ClientIP()); err != nil {
					logger.LogError(ctx, fmt.Sprintf("支付宝 查单入账失败 trade_no=%s user_id=%d error=%q", req.TradeNo, userId, err.Error()))
				} else {
					logger.LogInfo(ctx, fmt.Sprintf("支付宝 查单入账成功 trade_no=%s user_id=%d", req.TradeNo, userId))
				}
			} else if rsp.TradeStatus == alipay.TradeStatusClosed {
				if err = model.UpdatePendingTopUpStatus(req.TradeNo, model.PaymentProviderAlipay, common.TopUpStatusExpired); err == nil {
					logger.LogInfo(ctx, fmt.Sprintf("支付宝 查单关单 trade_no=%s user_id=%d", req.TradeNo, userId))
				}
			}
			UnlockOrder(req.TradeNo)
		} else if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("支付宝 查单请求失败 trade_no=%s user_id=%d error=%q rsp=%q", req.TradeNo, userId, err.Error(), common.GetJsonString(rsp)))
		}
		topUp = model.GetTopUpByTradeNo(req.TradeNo)
		if topUp == nil {
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值订单不存在"})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{"message": "success", "data": gin.H{
		"status": topUp.Status,
		"money":  topUp.Money,
	}})
}

// AlipayNotify 支付宝异步通知（公开回调）：验签 → 校验 → 幂等入账，响应纯文本 success/failure
func AlipayNotify(c *gin.Context) {
	ctx := c.Request.Context()
	if !isAlipayWebhookEnabled() {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 webhook 被拒绝 reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	if err := c.Request.ParseForm(); err != nil {
		logger.LogError(ctx, fmt.Sprintf("支付宝 webhook 表单解析失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	client := getAlipayClient()
	if client == nil {
		logger.LogError(ctx, fmt.Sprintf("支付宝 client 未初始化 path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	notification, err := client.DecodeNotification(ctx, c.Request.Form)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 webhook 验签失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf("支付宝 webhook 验签成功 trade_no=%s out_trade_no=%s trade_status=%s client_ip=%s", notification.TradeNo, notification.OutTradeNo, notification.TradeStatus, c.ClientIP()))

	if notification.AppId != setting.AlipayAppId {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 webhook app_id 不匹配 out_trade_no=%s app_id=%s client_ip=%s", notification.OutTradeNo, notification.AppId, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	if notification.TradeStatus != alipay.TradeStatusSuccess && notification.TradeStatus != alipay.TradeStatusFinished {
		// 关单等终态：将待支付订单标记过期，其余状态等待后续通知
		if notification.TradeStatus == alipay.TradeStatusClosed {
			LockOrder(notification.OutTradeNo)
			if err := model.UpdatePendingTopUpStatus(notification.OutTradeNo, model.PaymentProviderAlipay, common.TopUpStatusExpired); err == nil {
				logger.LogInfo(ctx, fmt.Sprintf("支付宝 充值订单已过期 out_trade_no=%s client_ip=%s", notification.OutTradeNo, c.ClientIP()))
			}
			UnlockOrder(notification.OutTradeNo)
		}
		_, _ = c.Writer.Write([]byte("success"))
		return
	}

	topUp := model.GetTopUpByTradeNo(notification.OutTradeNo)
	if topUp == nil {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 回调订单不存在 out_trade_no=%s trade_no=%s client_ip=%s", notification.OutTradeNo, notification.TradeNo, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}
	if topUp.PaymentProvider != model.PaymentProviderAlipay {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 订单支付网关不匹配 out_trade_no=%s order_provider=%s client_ip=%s", notification.OutTradeNo, topUp.PaymentProvider, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	// 金额校验（容差 0.01 元，防篡改）
	totalAmount, parseErr := strconv.ParseFloat(strings.TrimSpace(notification.TotalAmount), 64)
	if parseErr != nil || absFloat(totalAmount-topUp.Money) > 0.01 {
		logger.LogWarn(ctx, fmt.Sprintf("支付宝 回调金额不匹配 out_trade_no=%s order_money=%.2f notify_amount=%s client_ip=%s", notification.OutTradeNo, topUp.Money, notification.TotalAmount, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}

	LockOrder(notification.OutTradeNo)
	defer UnlockOrder(notification.OutTradeNo)
	if err := model.RechargeAlipay(notification.OutTradeNo, c.ClientIP()); err != nil {
		logger.LogError(ctx, fmt.Sprintf("支付宝 充值入账失败 out_trade_no=%s user_id=%d client_ip=%s error=%q", notification.OutTradeNo, topUp.UserId, c.ClientIP(), err.Error()))
		_, _ = c.Writer.Write([]byte("failure"))
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf("支付宝 充值成功 out_trade_no=%s user_id=%d client_ip=%s money=%.2f", notification.OutTradeNo, topUp.UserId, c.ClientIP(), topUp.Money))

	_, _ = c.Writer.Write([]byte("success"))
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
