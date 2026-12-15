# 模型定价新增「按秒计费」模式（per_second）

## Summary

为音视频模型新增第四种计费模式 `per_second`：在模型定价设置中可为单个模型选择"按秒计费"，单价以 **美元/秒** 填写（用户已确认，与现有按次计费单位一致）。结算时从上游响应的 `usage.duration_ms` 取时长（毫秒），**向上取整到秒**，公式：

```
billedSeconds = ceil(duration_ms / 1000)
quota = billedSeconds × priceUSD × QuotaPerUnit(500000) × groupRatio
```

示例：`duration_ms=25080` → 26 秒。仅覆盖**同步响应**链路（用户已确认）；异步视频任务链路、价格广场展示、豆包语音硬编码费率均不在本次范围。不使用 `final_duration_ms`（用户明确指定取 `duration_ms`）。

## Current State Analysis

- 计费模式分发入口：`setting/billing_setting/tiered_billing.go` 的 `GetBillingMode(model)`，现有 `ratio`（默认）/`tiered_expr`；按次计费由 `ModelPrice` map 是否有值决定（`PriceData.UsePrice`）。配置按模型名存于 `billing_setting.billing_mode`（options 表，config.GlobalConfig 注册）。
- 预扣：`relay/helper/price.go` `ModelPriceHelper` L67-164，L73 先查 tiered 分支；按次预扣 L120。`types/price_data.go` `PriceData` 承载计费快照（冻结在 `relayInfo.PriceData`）。
- 结算：`service/text_quota.go` `PostTextConsumeQuota` L332（所有文本/音频/图像 handler 共用），`service/quota.go` `PostAudioConsumeQuota` L279。两处都有 `TotalTokens==0 → quota=0 不扣费` 的守卫（text_quota.go L313/L375、quota.go L338）——**音视频响应可能 0 token 但有时长，必须绕过该守卫**。
- `dto.Usage`（`dto/openai_response.go` L223-243）目前没有任何 duration 字段；全仓库无 `duration_ms` 解析。OpenAI 兼容链路把上游 usage 反序列化到 `dto.Usage`，加字段即可自动解析并透传给客户端。
- 内部价格单位为美元：`common.QuotaPerUnit = 500000`（$1 = 500000 quota）。
- 前端定价表单：`web/default/src/features/system-settings/models/model-pricing-core.ts` L40 `PricingMode = 'per-token' | 'per-request' | 'tiered_expr'`；`model-pricing-sheet.tsx`（L188-194 编辑态模式判定、L331-337 handleModeChange、L437-460 buildSubmitData、L550/L638 Tabs）；落盘在 `model-ratio-visual-editor.tsx` `persistPricingData` L452-584（tiered 写 billingModeMap+billingExprMap，按次写 priceMap，按量写 ratioMap 等）。
- 日志详情按 `other.billing_mode` 分发：`web/default/src/features/usage-logs/components/dialogs/details-dialog.tsx`（L153/L423/L965 判断 tiered_expr）、`lib/format.ts` L255、`components/columns/common-logs-columns.tsx` L152、`types.ts` L161-163。

## Proposed Changes

### 后端

1. **setting/billing_setting/tiered_billing.go**
   - 常量区新增 `BillingModePerSecond = "per_second"`。

2. **types/price_data.go**
   - `PriceData` 新增 `UseSecondPrice bool`（`ModelPrice` 复用为美元/秒单价）。

3. **dto/openai_response.go**
   - `Usage` 新增 `DurationMs *float64 \`json:"duration_ms,omitempty"\``（指针+omitempty，遵循项目 DTO 规则；不加 final_duration_ms）。

4. **relay/helper/price.go — ModelPriceHelper**
   - 在 L73 tiered 分支之后新增 per_second 分支：`GetBillingMode == BillingModePerSecond` 时：
     - `GetModelPrice(info.OriginModelName, false)` 取单价；未配置返回 `modelPriceNotConfiguredError`。
     - 预扣：请求时无法得知实际时长，按固定估算秒数常量 `perSecondPreConsumeSeconds = 10` 预扣：`int(modelPrice × 10 × QuotaPerUnit × groupRatio)`，结算时多退少补（SettleBilling 已支持）。
     - 免费模型处理与现有分支一致：`!EnableFreeModelPreConsume` 且（groupRatio==0 或 price==0）→ 预扣 0、freeModel=true。
     - 返回 `PriceData{UseSecondPrice: true, ModelPrice: price, GroupRatioInfo, QuotaToPreConsume, FreeModel}` 并赋给 `info.PriceData`（冻结快照，结算用预扣时的价格/分组，与 tiered 同哲学）。
   - `HasModelBillingConfig` L227：新增 mode==per_second 且 ModelPrice 已配置 → true。

5. **service/per_second_settle.go（新文件）**
   - `func TryPerSecondSettle(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) (applied bool, quota int, billedSeconds int, durationMs float64)`
   - 逻辑：
     - `!relayInfo.PriceData.UseSecondPrice` → `false, 0, 0, 0`。
     - usage 为 nil / DurationMs 为 nil / <=0 → `true, 0, 0, 0`（模式已冻结为按秒，无时长则按 0 秒计费并退还预扣，不回退 token 计费）。
     - `billedSeconds = int(math.Ceil(*usage.DurationMs / 1000))`。
     - quota 用 decimal：`seconds × ModelPrice × QuotaPerUnit × GroupRatioInfo.GroupRatio`，`Round(0)`。
   - 独立函数理由：text 与 audio 两个结算入口共用，且是稳定业务概念（仿 tiered_settle.go）。

6. **service/text_quota.go — PostTextConsumeQuota**
   - 在 tiered 结算块（L344-357）之后新增：
     ```go
     perSecondApplied, perSecondQuota, billedSeconds, durationMs := TryPerSecondSettle(relayInfo, usage)
     if perSecondApplied {
         summary.Quota = perSecondQuota
         // extraContent 追加计费说明：按秒计费 X 秒 × $Y/秒，分组倍率 Z；billedSeconds==0 时提示"上游未返回时长信息，按 0 秒计费"
     }
     ```
   - L375 守卫改为 `if summary.TotalTokens == 0 && !(perSecondApplied && billedSeconds > 0)`，使 0 token 但有时长的请求正常累计用量并扣费。
   - other 注入（仿 InjectTieredBillingInfo，直接内联）：`other["billing_mode"]="per_second"`、`other["duration_ms"]`、`other["billed_seconds"]`、`other["price_per_second"]=relayInfo.PriceData.ModelPrice`。
   - `calculateTextQuotaSummary` 内部不改（其 TotalTokens==0 置零会被上面的覆盖取代）。

7. **service/quota.go — PostAudioConsumeQuota**
   - 同模式：tiered 块后调用 `TryPerSecondSettle` 覆盖 quota；`totalTokens==0` 守卫同样加 `&& !(perSecondApplied && billedSeconds>0)`；logContent 与 other map 写入 per_second 计费信息（other 构建处在 L350 之后，实施时就地阅读）。

8. **service/per_second_settle_test.go（新文件，table tests，require/assert）**
   - 固定输入精确断言，fixture 显式构造 `relayInfo.PriceData`：
     - 25080ms、$0.1/秒、groupRatio 0.5 → 26 秒、quota 650000。
     - 25000ms 整除边界 → 25 秒。
     - DurationMs nil / usage nil → applied=true、quota=0。
     - UseSecondPrice=false → applied=false。
     - groupRatio=1 与 0.5 对比验证分组倍率生效。

### 前端（web/default）

9. **features/system-settings/models/model-pricing-core.ts**
   - L40 `PricingMode` 增加 `'per_second'`。
   - `buildPreviewRows` 增加 per_second 分支：预览行 `BillingMode: per_second` + `ModelPrice: $x /second`。

10. **features/system-settings/models/model-pricing-sheet.tsx**
    - 编辑态模式判定（L188-194）：`billingMode==='per_second'` 优先判为 per_second（先于 price 判定）。
    - Tabs 增加第四个 TabsTrigger `per_second`，文案 `t('Per second')`。
    - per_second 面板复用现有 `price` 表单字段，标签/说明改为 `t('Price per second (USD)')`，说明文案注明"按上游返回的 duration_ms 向上取整到秒计费"。
    - `handleModeChange`（L331-337）与 `buildSubmitData`（L437-460）：per_second 提交 `{ price, billingMode: 'per_second' }`。

11. **features/system-settings/models/model-ratio-visual-editor.tsx — persistPricingData**
    - 在 tiered 分支后新增：`data.billingMode === 'per_second'` → `billingModeMap[name]='per_second'` + `setIfPresent(priceMap, name, data.price)`（单价复用 ModelPrice map）。
    - 表格中若有计费模式标签/ badge 映射（按次/按量/表达式），补 per_second 显示；实施时就地确认。

12. **features/usage-logs 日志详情**
    - `types.ts`：other 类型补 `duration_ms?: number`、`billed_seconds?: number`、`price_per_second?: number`。
    - `dialogs/details-dialog.tsx`：仿 tiered_expr 分支新增 per_second 展示（时长 ms、计费秒数、$/秒单价）。
    - `lib/format.ts` L255、`components/columns/common-logs-columns.tsx` L152：billing_mode 标签映射补 per_second（如现有映射只认 tiered_expr，则加对应文案）。

13. **i18n**
    - 新增文案 key（'Per second'、'Price per second (USD)'、按秒计费详情文案等），补齐 en/zh/fr/ja/ru/vi 六个 locale，`bun run i18n:sync`。

### 不需要改动

- JSON 直编辑（ratio-settings-card.tsx / model-ratio-form.tsx）与上游同步（upstream-ratio-sync）对 billing_mode map 是通用透传，per_second 值自动兼容。
- 异步任务链路（relay_task.go、各 task adaptor）、价格广场、classic 前端、豆包语音硬编码费率：本次不动。

## Assumptions & Decisions

- 单价单位：**美元/秒**（用户确认）；复用 `ModelPrice` map 存储，`billing_setting.billing_mode` 存 `per_second`，无需新配置键/迁移。
- 时长字段：只取 `usage.duration_ms`（用户明确指定），向上取整；不用 final_duration_ms。
- 分组倍率照常参与（与按次计费一致）；缓存分组计价开关与本模式无关。
- 预扣按固定 10 秒估算，结算多退少补；上游未返回时长时按 0 秒计费（退还预扣）并在日志内容中提示。
- 0 token 但有时长的响应正常扣费（绕过 TotalTokens==0 守卫）。
- 模式在预扣时冻结进 PriceData，请求中途改价不影响本次结算。

## Verification

1. `go build ./...`；`go test ./service/ -run TestTryPerSecondSettle -v`；`go test ./relay/helper/ ./setting/...`（确认无回归）。
2. `cd web/default && bun run typecheck`；`bunx oxlint -c .oxlintrc.json <改动文件>`（修复改动文件的所有 error，既有无关报错不顺手改）。
3. `bun run i18n:sync` 确认六语言齐全。
4. 手工核对示例：duration_ms=25080、$0.1/秒、分组 0.5 → 26 秒、quota 650000（$1.3）。