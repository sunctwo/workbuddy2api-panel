package workbuddy

import (
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// classForKind 把既有 WorkBuddy 分类映射为中性错误类别。
//
// 分类规则仍由 upstream.Classify 单一维护；这里只建立边界 DTO，避免核心
// 中转引用 WorkBuddy 的 ErrKind。
func classForKind(kind upstream.ErrKind) port.ErrorClass {
	switch kind {
	case upstream.ErrHardCredit:
		return port.ErrorQuotaExhausted
	case upstream.ErrSoftRate:
		return port.ErrorRateLimited
	case upstream.ErrSessionDead:
		return port.ErrorSessionExpired
	case upstream.ErrNotFound:
		return port.ErrorNotFound
	case upstream.ErrServer:
		return port.ErrorUpstreamServer
	case upstream.ErrContentBlocked:
		return port.ErrorContentBlocked
	case upstream.ErrBadParams:
		return port.ErrorBadParams
	case upstream.ErrAccountFault:
		return port.ErrorAccountFault
	case upstream.ErrChannelRefused:
		return port.ErrorChannelRejected
	case upstream.ErrModelBlocked:
		return port.ErrorModelUnavailable
	case upstream.ErrWafBlock:
		return port.ErrorWAFBlocked
	case upstream.ErrPromptTooLong:
		return port.ErrorPromptTooLong
	case upstream.ErrImageInvalid:
		return port.ErrorInvalidImage
	case upstream.ErrUpstreamBusy:
		return port.ErrorCapacityFull
	case upstream.ErrClient:
		return port.ErrorClientError
	default:
		return port.ErrorNone
	}
}

// kindForClass 供 WorkBuddy hint 适配使用，不暴露给核心。
func kindForClass(class port.ErrorClass) upstream.ErrKind {
	switch class {
	case port.ErrorQuotaExhausted:
		return upstream.ErrHardCredit
	case port.ErrorRateLimited:
		return upstream.ErrSoftRate
	case port.ErrorSessionExpired:
		return upstream.ErrSessionDead
	case port.ErrorNotFound:
		return upstream.ErrNotFound
	case port.ErrorUpstreamServer:
		return upstream.ErrServer
	case port.ErrorContentBlocked:
		return upstream.ErrContentBlocked
	case port.ErrorBadParams:
		return upstream.ErrBadParams
	case port.ErrorAccountFault:
		return upstream.ErrAccountFault
	case port.ErrorChannelRejected:
		return upstream.ErrChannelRefused
	case port.ErrorModelUnavailable:
		return upstream.ErrModelBlocked
	case port.ErrorWAFBlocked:
		return upstream.ErrWafBlock
	case port.ErrorPromptTooLong:
		return upstream.ErrPromptTooLong
	case port.ErrorInvalidImage:
		return upstream.ErrImageInvalid
	case port.ErrorCapacityFull:
		return upstream.ErrUpstreamBusy
	case port.ErrorClientError:
		return upstream.ErrClient
	default:
		return upstream.ErrNone
	}
}

func classify(kind upstream.ErrKind, status int, raw string, retryAfter time.Duration) port.PlatformError {
	err := port.PlatformError{
		Class:      classForKind(kind),
		Status:     status,
		Message:    raw,
		RetryAfter: retryAfter,
	}
	switch kind {
	case upstream.ErrSoftRate:
		err.ModelScoped = upstream.IsModelRateLimit(raw)
		err.ResetAt, _ = upstream.ParseRateReset(raw)
	case upstream.ErrAccountFault:
		err.AccountRestricted = upstream.IsAccountRestricted(raw)
	case upstream.ErrModelBlocked:
		err.ModelBlockReason = upstream.ModelBlockReasonFor(raw)
	}
	return err
}

// ClassifyHTTP 实现 port.ErrorClassifier：保留 upstream.Classify 的既有判定，
// 并补齐核心池策略所需的中性元数据。
func (a *Adapter) ClassifyHTTP(status int, body []byte, retryAfter time.Duration) port.PlatformError {
	raw := string(body)
	return classify(upstream.Classify(status, raw), status, raw, retryAfter)
}

// ClassifyFrame 实现 port.ErrorClassifier：SSE error 帧沿用 FrameKind 的既有
// 6004 优先判定，再归一为同一个 PlatformError。
func (a *Adapter) ClassifyFrame(payload []byte) port.PlatformError {
	raw := string(payload)
	return classify(upstream.FrameKind(raw), 0, raw, 0)
}

// Hint 实现 port.ErrorHinter：文案仍由 WorkBuddy 的 GatewayHint 单一维护。
func (a *Adapter) Hint(err port.PlatformError, body []byte, ctx port.HintContext) string {
	msg := string(body)
	if msg == "" {
		msg = err.Message
	}
	return upstream.GatewayHint(kindForClass(err.Class), msg, upstream.HintContext{
		Model:               ctx.Model,
		HasImage:            ctx.HasImage,
		ModelSupportsImages: ctx.ModelSupportsImages,
		ModelInCatalog:      ctx.ModelInCatalog,
	})
}

var (
	_ port.ErrorClassifier = (*Adapter)(nil)
	_ port.ErrorHinter     = (*Adapter)(nil)
)
