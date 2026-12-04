# 支付宝直连充值功能实现计划

> 需求：增加一个可以直接对接支付宝支付的功能，用于完成用户直接充值。
> 已确认决策：收单方式「当面付扫码 + 电脑网站支付（跳转）」两种都支持（手机端自动走手机网站支付）；前端仅改 `web/default`。

## 一、概要

新增「支付宝官方直连」支付渠道（`PaymentProvider = alipay`），与现有 epay/Stripe/Creem/Waffo 渠道并列，复用现有 `TopUp` 订单模型、`LockOrder` 幂等入账、支付合规开关（`IsPaymentComplianceConfirmed`）与「管理员配置 → option 表 → availability 判定 → 前端支付方式列表」的既有链路。

支付方式（由前端按设备自动选择 `channel`）：

* `qr`：当面付扫码（`alipay.trade.precreate`），PC 默认，页面弹二维码 + 轮询查单
* `page`：电脑网站支付（`alipay.trade.page.pay`），扫码弹窗内提供「改用网页支付」入口
* `wap`：手机网站支付（`alipay.trade.wap.pay`），移动端默认，直接跳转

说明：本计划按支付宝开放平台「标准商户产品」（当面付/电脑网站支付/手机网站支付）实现，不涉及支付宝「AI 付」新产品线（AI 按量付费 / AI 网页应用收款）。如后续要接 AI 付，另行评估。

## 二、现状分析（探索结论）

* 订单模型：`model/topup.go` 的 `TopUp` 已有 `PaymentMethod` / `PaymentProvider` 字段与各渠道 `Recharge*` 入账函数；状态常量在 `common/constants.go`（pending/success/failed/expired）。
* 渠道样板：`controller/topup_stripe.go`（官方 SDK 直连 + webhook 验签 + 幂等入账的完整参照）；`controller/topup.go` 的 `RequestEpay`/`EpayNotify`（人民币计价 `getPayMoney`、`LockOrder`、`RecordTopupLog` 参照）。
* 启用判定：`controller/payment_webhook_availability.go` 集中管理各渠道 `isXxxTopUpEnabled()`，全部要求合规确认。
* 配置链路：`setting/payment_*.go` 变量 → `model/option.go` `OptionMap` 注册 + `updateOptionMap` case → 管理端 `web/default/src/features/system-settings/billing/index.tsx` 的 `defaultSettings` + `integrations/payment-settings-section.tsx` 的 zod schema 与表单。
* 路由：`router/api-router.go` —— 公开回调挂 `userRoute`（同 `/epay/notify`），下单/查单挂 `selfRoute`（带 `CriticalRateLimit`）。
* 前端：`web/default/src/features/wallet/` —— `use-topup-info.ts` 解析 `pay_methods`，`recharge-form-card.tsx` 渲染支付方式按钮，`index.tsx` 的 `handlePaymentConfirm` 分发（参照 `use-creem-payment.ts` / `use-waffo-pancake-payment.ts` 独立 hook 模式）；`qrcode.react` 已在依赖中。
* 回调地址：`service.GetCallbackAddress()`（支持 `CustomCallbackAddress` 覆盖）；同步跳转 `controller/return_path.go` 的 `paymentReturnPath()`（基于 `ServerAddress` + 主题感知路径）。

## 三、技术决策

1. **SDK**：引入 `github.com/smartwalle/alipay/v3`（Go 生态主流支付宝 SDK，RSA2 签名/验签、page/wap/precreate/query 齐全；项目已有 stripe-go、waffo-go 等官方/第三方 SDK 先例）。执行阶段需联网 `go get`。
2. **凭证模式**：公钥模式（非证书模式）。管理员配置：`AppId` + 商户应用私钥 + 支付宝公钥。
3. **计价**：完全复用 epay 的人民币计价链路：`getPayMoney(amount, group)`（`operation_setting.Price` × 分组倍率 × 预设折扣），支付宝以 CNY 收款，金额公式与易支付一致。
4. **渠道标识**：`PaymentMethod = "alipay_direct"`（支付方式，前端支付方式列表的 type，避免与易支付聚合的 `"alipay"` 冲突）、`PaymentProvider = "alipay"`（通道，区分官方直连与 epay 聚合）。
5. **入账幂等**：与 epay 一致——`LockOrder(tradeNo)` + `PaymentProvider` 匹配校验 + `Status == pending` 校验，通过后置 success 并 `IncreaseUserQuota`。
6. **回调响应**：验签/处理成功返回纯文本 `success`（支付宝要求，否则按策略重发通知），失败返回 `failure`。

## 四、后端改动

### 4.1 依赖

* `go get github.com/smartwalle/alipay/v3`（`go.mod` / `go.sum`）。

### 4.2 新增 `setting/payment_alipay.go`

```go
var AlipayAppId = ""        // 支付宝开放平台应用 APPID
var AlipayPrivateKey = ""   // 商户应用私钥（PKCS8，去除头尾与换行的裸串）
var AlipayPublicKey = ""    // 支付宝公钥（用于回调验签，公钥模式）
var AlipayGatewayUrl = ""   // 网关地址，空则用 https://openapi.alipay.com/gateway.do；沙箱配 https://openapi-sandbox.dl.alipaydev.com/gateway.do
var AlipayNotifyUrl = ""    // 可选覆盖，空则 GetCallbackAddress()+/api/user/alipay/notify
var AlipayMinTopUp = 1      // 最小充值额度（单位与 MinTopUp 一致）
```

### 4.3 `model/topup.go`

* 常量组追加：`PaymentMethodAlipay = "alipay_direct"`、`PaymentProviderAlipay = "alipay"`。
* 新增 `RechargeAlipay(tradeNo string, callerIp string) error`：参照 `RechargeWaffo`（行级锁 + provider 匹配 + pending 校验 + `Amount × QuotaPerUnit` 入账 + 事务外 `RecordTopupLog`），作为 notify 与主动查单共用的入账函数。TRADE\_CLOSED 类关单场景另走 `UpdatePendingTopUpStatus(tradeNo, PaymentProviderAlipay, common.TopUpStatusExpired)`。

### 4.4 新增 `controller/topup_alipay.go`（核心）

* `AlipayPayRequest{ Amount int64; PaymentMethod string; Channel string }`（channel: `qr` | `page` | `wap`，缺省按 `qr`）。
* `getAlipayClient()`：懒初始化 smartwalle 客户端（AppId + 商户私钥 + 支付宝公钥；网关取 `AlipayGatewayUrl`，空用生产网关）；配置缺失返回 nil。
* `RequestAlipayPay(c)`：
  1. 校验：amount ≥ `max(getMinTopup(), AlipayMinTopUp 换算)`、`payMoney ≥ 0.01`、`isAlipayTopUpEnabled()`；
  2. `payMoney := getPayMoney(req.Amount, group)`；生成 `tradeNo`（沿用 epay 的 `USR%dNO%s` 格式）；
  3. 按 channel 调 SDK：`qr` → `alipay.trade.precreate`（得 `qr_code` 字符串）；`page` → `alipay.trade.page.pay`（得带签名跳转 URL）；`wap` → `alipay.trade.wap.pay`；`notify_url` 用 `AlipayNotifyUrl` 或默认拼接；return\_url 用 `paymentReturnPath("/wallet")`；
  4. 创建 `TopUp`（`PaymentMethod: alipay_direct`，`PaymentProvider: alipay`，`Status: pending`，Money=payMoney）落库；
  5. 返回 `{ pay_type: channel, qr_code / pay_link, trade_no, money }`（沿用 `{message, data}` 包装，同 epay 响应风格）。
* `AlipayNotify(c)`（公开回调）：
  1. `isAlipayWebhookEnabled()` 否则拒绝；解析 form 参数；
  2. SDK 验签（支付宝公钥 RSA2）；校验 `app_id` 与配置一致；
  3. `trade_status ∈ {TRADE_SUCCESS, TRADE_FINISHED}` 时：按 `out_trade_no` 查订单，校验 provider、`total_amount` 与 `topUp.Money` 差值 ≤ 0.01，`LockOrder` → `RechargeAlipay` 入账；
  4. 响应纯文本 `success` / `failure`，全程结构化日志（参照 EpayNotify 的日志格式，前缀「支付宝」）。
* `RequestAlipayQuery(c)`（登录态）：入参 `{ trade_no }`；校验订单存在且 `user_id` 为当前用户；调 `alipay.trade.query`——上游成功且本地 pending → `RechargeAlipay` 幂等入账；上游 `TRADE_CLOSED` 且本地 pending → 标记 expired；返回 `{ status, money }` 供前端轮询。
* 金额请求复用现有 `POST /api/user/amount`（`RequestAmount`，人民币同口径），不新增 amount 接口。

### 4.5 `controller/payment_webhook_availability.go`

追加：

```go
func isAlipayTopUpEnabled() bool { // 合规确认 + AppId/私钥/支付宝公钥齐全 }
func isAlipayWebhookEnabled() bool { return isAlipayTopUpEnabled() }
```

### 4.6 `controller/topup.go` — `GetTopUpInfo`

参照 Stripe 追加模式：`isAlipayTopUpEnabled()` 时向 `payMethods` 追加 `{name: "支付宝", icon: "SiAlipay", type: "alipay_direct", min_topup: AlipayMinTopUp}`；`data` 增加 `"enable_alipay_topup"`。

### 4.7 `model/option.go`

`OptionMap` 注册 6 个新 key（`AlipayAppId` / `AlipayPrivateKey` / `AlipayPublicKey` / `AlipayGatewayUrl` / `AlipayNotifyUrl` / `AlipayMinTopUp`）+ `updateOptionMap` 对应 case（参照 `StripeApiSecret` 的写法，line 407 附近）。

### 4.8 `router/api-router.go`

* 公开回调（与 `/epay/notify` 同级，line 78 附近）：`userRoute.POST("/alipay/notify", anonymousRequestBodyLimit, controller.AlipayNotify)` + GET 同注册（支付宝通知固定 POST，GET 保险起见与 epay 对齐）。
* 登录态（`selfRoute`，line 104 附近）：`POST /alipay/pay`（`CriticalRateLimit`）、`POST /alipay/query`（`CriticalRateLimit`）。

## 五、前端改动（web/default）

### 5.1 `features/wallet/types.ts`

`TopupInfo` 增加 `enable_alipay_topup?: boolean`；新增 `AlipayPaymentRequest/AlipayPaymentResponse/AlipayQueryRequest/AlipayQueryResponse` 类型。

### 5.2 `features/wallet/api.ts`

* `requestAlipayPayment(request)` → `POST /api/user/alipay/pay`
* `queryAlipayOrder(tradeNo)` → `POST /api/user/alipay/query`

### 5.3 `features/wallet/lib/payment.ts`

* `PAYMENT_TYPES` 增加 `ALIPAY_DIRECT = 'alipay_direct'`；`isAlipayDirectPayment(type)`。
* `getPaymentIcon`：确认 icon 参数路径已能按 `method.icon === 'SiAlipay'` 渲染（epay 支付宝已用此值）；若其内部按 type 硬编码匹配，则把 `alipay_direct` 加入同一映射。

### 5.4 新增 `features/wallet/hooks/use-alipay-payment.ts`

参照 `use-waffo-pancake-payment.ts` 独立 hook：

* `processAlipayPayment(amount, channel)`：设备检测（`/Android|iPhone|iPad|Mobile/i` 命中默认 `wap`，否则默认 `qr`）；调 `requestAlipayPayment`；返回统一结果供 UI 分发：
  * `{ kind: 'qr', qrCode, tradeNo, money }` → 打开扫码弹窗
  * `{ kind: 'link', payLink }` → `window.open(payLink)`
  * 失败 toast（i18n 文案）。

### 5.5 新增 `features/wallet/components/dialogs/alipay-qr-dialog.tsx`

* `qrcode.react`（`QRCodeSVG`）渲染 `qrCode`；显示应付金额与订单号；
* 每 3s 轮询 `queryAlipayOrder`（组件卸载/支付成功即停止）：`success` → toast、关闭弹窗、回调刷新余额（`fetchUser`）与订单历史；超时（如 15 分钟）提示可重试或改用网页支付；
* 「改用网页支付」按钮 → 重新下单（channel=`page`）并 `window.open`；
* 复用现有 Dialog UI 组件与 i18n。

### 5.6 `features/wallet/index.tsx`

* 引入 `useAlipayPayment` 与扫码弹窗 state（`alipayQr: { qrCode, tradeNo, money } | null`）；
* `handlePaymentConfirm` 增加分支：`isAlipayDirectPayment(selectedPaymentMethod.type)` → `processAlipayPayment(topupAmount, 'auto')`，按返回 kind 打开弹窗或跳转；成功/关闭后 `fetchUser()`。

### 5.7 管理端 `features/system-settings/`

* `billing/index.tsx`：`defaultBillingSettings` 增加 6 个 Alipay key 默认值（空串 / `1`）。
* `integrations/payment-settings-section.tsx`：`paymentSchema` 增加 `AlipayAppId` / `AlipayPrivateKey` / `AlipayPublicKey` / `AlipayGatewayUrl` / `AlipayNotifyUrl` / `AlipayMinTopUp` 字段；Tabs 增加「支付宝直连」分组：密钥类字段用密码输入 + 显隐切换（参照现有 Stripe/Waffo 私钥字段样式），网关与回调地址字段带 placeholder（生产网关默认值说明）、每字段附简短描述文案。

## 六、i18n

* `web/default/src/i18n/locales/{en,zh,fr,ja,ru,vi}.json` 新增支付宝充值相关 key，例如：`Alipay QR Payment`、`Scan the QR code with Alipay to complete payment`、`Payment will be credited automatically after completion`、`Pay via Alipay web page instead`、`Payment received`、`Payment timed out, please try again`、`Alipay Direct`（设置分组）、各设置字段 label/描述。
* `bun run i18n:sync`（在 `web/default/` 下执行）同步 key。

## 七、验证步骤

1. 后端：`go build ./...`、`go vet ./...`；`gofmt` 检查新文件。
2. 单测：`controller/payment_webhook_availability_test.go` 增加 alipay 用例（未确认合规 → false；三项凭证齐全 → true；缺公钥 → false），遵循项目 testify 规范。
3. 前端：`bun run typecheck`、改动文件 `bunx oxlint` 零新增 error、`bun run format:check`（如格式不符用 `bun run format` 仅格式化本次改动文件）。
4. 手工验证（管理员配置真实或沙箱凭证后）：
   * 充值页出现「支付宝」支付方式（配置齐全 + 合规已确认）；未配置时不出现；
   * PC 下单 → 返回 `qr_code` → 弹窗展示二维码 → 支付宝（沙箱钱包）扫码支付 → 通知到达验签入账 / 或轮询查单入账 → 余额增加、订单历史变 success、管理员充值日志有记录；
   * 扫码弹窗「改用网页支付」→ 跳转支付宝收银台；移动端 UA 模拟 → 默认 wap 跳转；
   * 异常路径：金额不符的伪造通知被拒绝（failure）、重复通知幂等（第二次不重复入账）、`/alipay/query` 查询他人订单被拒、未登录回调路由不冲突。
5. 回归：确认 epay/Stripe 充值不受影响（`GetTopUpInfo` 仅追加条目；未动公共函数签名）。

## 八、假设与范围边界

* 公钥模式（非证书模式）；如需证书模式后续扩展。
* 仅充值（TopUp）；订阅套餐支付宝支付（`subscription_payment_*` 一族）不在本期范围。
* `web/classic` 前端不接入（用户确认仅 default）。
* 计价复用 `operation_setting.Price`（CNY 口径）与分组倍率、预设折扣；不新增独立单价配置。
* 无 DB schema 变更、无数据迁移。
* 需要管理员在支付宝开放平台完成：创建网页/移动应用、签约「当面付」「电脑网站支付」「手机网站支付」产品、配置应用公钥并取得支付宝公钥——属于产品开通前置条件，不在代码改动内。
