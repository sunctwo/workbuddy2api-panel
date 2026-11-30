package port

import "time"

// ErrorClass 是平台无关的错误类别。
//
// 核心中转只按类别执行重试、冷却、禁用和对外响应策略；具体平台业务码、
// 文案和恢复时间由适配器分类后填入 PlatformError。
type ErrorClass int

const (
	ErrorNone ErrorClass = iota
	ErrorQuotaExhausted
	ErrorRateLimited
	ErrorSessionExpired
	ErrorNotFound
	ErrorUpstreamServer
	ErrorContentBlocked
	ErrorBadParams
	ErrorAccountFault
	ErrorChannelRejected
	ErrorModelUnavailable
	ErrorWAFBlocked
	ErrorPromptTooLong
	ErrorInvalidImage
	ErrorCapacityFull
	ErrorClientError
)

// String 返回中性类别名，供日志与测试使用。
func (c ErrorClass) String() string {
	switch c {
	case ErrorNone:
		return "none"
	case ErrorQuotaExhausted:
		return "quota_exhausted"
	case ErrorRateLimited:
		return "rate_limited"
	case ErrorSessionExpired:
		return "session_expired"
	case ErrorNotFound:
		return "not_found"
	case ErrorUpstreamServer:
		return "upstream_server"
	case ErrorContentBlocked:
		return "content_blocked"
	case ErrorBadParams:
		return "bad_params"
	case ErrorAccountFault:
		return "account_fault"
	case ErrorChannelRejected:
		return "channel_rejected"
	case ErrorModelUnavailable:
		return "model_unavailable"
	case ErrorWAFBlocked:
		return "waf_blocked"
	case ErrorPromptTooLong:
		return "prompt_too_long"
	case ErrorInvalidImage:
		return "invalid_image"
	case ErrorCapacityFull:
		return "capacity_full"
	case ErrorClientError:
		return "client_error"
	default:
		return "unknown"
	}
}

// PlatformError 是适配器交给核心中转的标准错误信封。
//
// Message 保留完整上游原文，供 error-passthrough 使用；核心不得再用平台
// 业务码或平台文案重新分类。ResetAt/ModelScoped/AccountRestricted/
// ModelBlockReason 只承载池策略所需的中性元数据。
type PlatformError struct {
	Class             ErrorClass
	Status            int
	Message           string
	RetryAfter        time.Duration
	ResetAt           time.Time
	ModelScoped       bool
	AccountRestricted bool
	ModelBlockReason  string
}

// Error 实现 error，保留上游原文。
func (e PlatformError) Error() string { return e.Message }

// HintContext 是生成 gateway_hint 所需的请求侧上下文。
type HintContext struct {
	Model               string
	HasImage            bool
	ModelSupportsImages bool
	ModelInCatalog      bool
}

// ErrorClassifier 是平台适配器可选实现的错误分类契约。
//
// HTTP 与 SSE error 帧是两个入口：前者有真实状态码和 Retry-After，后者发生
// 在 200 开流之后，只有帧原文。适配器负责把两者归一到同一 ErrorClass。
type ErrorClassifier interface {
	ClassifyHTTP(status int, body []byte, retryAfter time.Duration) PlatformError
	ClassifyFrame(payload []byte) PlatformError
}

// ErrorHinter 是平台适配器可选实现的 gateway_hint 契约。
type ErrorHinter interface {
	Hint(err PlatformError, body []byte, ctx HintContext) string
}

// NoHealthyAccountHint 是核心本地调度错误固定提示，与平台错误提示分开。
const NoHealthyAccountHint = "no healthy account available in pool; check /status or retry later"
