package operation_setting

import "github.com/QuantumNous/new-api/setting/config"

type QuotaSetting struct {
	EnableFreeModelPreConsume         bool `json:"enable_free_model_pre_consume"`         // 是否对免费模型启用预消耗
	TrustQuota                        int  `json:"trust_quota"`                           // 免预扣信任额度阈值（0 表示禁用信任旁路，所有请求均执行原子预扣）
	DefaultPreConsumeCompletionTokens int  `json:"default_pre_consume_completion_tokens"` // 按量文本请求未指定 max_tokens 时的默认预估输出 Token 数
	EnableStreamQuotaCutoff           bool `json:"enable_stream_quota_cutoff"`            // 是否启用流式输出实时额度熔断
	MaxOverdraftQuota                 int  `json:"max_overdraft_quota"`                   // 流式实时熔断允许的最大透支额度（例如 25000 = $0.05）
	LowQuotaConcurrencyThreshold      int  `json:"low_quota_concurrency_threshold"`       // 触发低余额在途并发保护的额度阈值（0 表示禁用）
	LowQuotaMaxConcurrency            int  `json:"low_quota_max_concurrency"`             // 低余额状态下单账户/单令牌允许的最大在途并发数
	EnableUpstreamErrorRewrite        bool `json:"enable_upstream_error_rewrite"`         // 是否启用上游渠道欠费/密钥/套娃特征错误防穿透重写
}

// 默认配置
var quotaSetting = QuotaSetting{
	EnableFreeModelPreConsume:         true,
	TrustQuota:                        0,
	DefaultPreConsumeCompletionTokens: 1024,
	EnableStreamQuotaCutoff:           true,
	MaxOverdraftQuota:                 25000,
	LowQuotaConcurrencyThreshold:      250000,
	LowQuotaMaxConcurrency:            2,
	EnableUpstreamErrorRewrite:        true,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("quota_setting", &quotaSetting)
}

func GetQuotaSetting() *QuotaSetting {
	return &quotaSetting
}
