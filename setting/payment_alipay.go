package setting

const AlipayDefaultGatewayUrl = "https://openapi.alipay.com/gateway.do"

var (
	AlipayAppId      = "" // 支付宝开放平台应用 APPID
	AlipayPrivateKey = "" // 商户应用私钥（公钥模式，裸串或带 PEM 头均可）
	AlipayPublicKey  = "" // 支付宝公钥（用于回调验签，公钥模式）
	AlipayGatewayUrl = "" // 网关地址；空则用生产网关，沙箱环境填 https://openapi-sandbox.dl.alipaydev.com/gateway.do
	AlipayNotifyUrl  = "" // 可选异步通知地址覆盖；空则用回调域名 + /api/user/alipay/notify
	AlipayMinTopUp   = 1  // 最小充值额度（单位与 MinTopUp 一致）
)
