package server

import (
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// legacyPlatformError 是 nil Registry / 适配器未实现错误能力时的兼容转换。
// 生产路径由 WorkBuddy adapter 提供同一映射；这里保留旧测试与裸使用语义。
func legacyPlatformError(kind upstream.ErrKind, status int, body string, retryAfter time.Duration) port.PlatformError {
	err := port.PlatformError{
		Status:     status,
		Message:    body,
		RetryAfter: retryAfter,
	}
	switch kind {
	case upstream.ErrHardCredit:
		err.Class = port.ErrorQuotaExhausted
	case upstream.ErrSoftRate:
		err.Class = port.ErrorRateLimited
		err.ModelScoped = upstream.IsModelRateLimit(body)
		err.ResetAt, _ = upstream.ParseRateReset(body)
	case upstream.ErrSessionDead:
		err.Class = port.ErrorSessionExpired
	case upstream.ErrNotFound:
		err.Class = port.ErrorNotFound
	case upstream.ErrServer:
		err.Class = port.ErrorUpstreamServer
	case upstream.ErrContentBlocked:
		err.Class = port.ErrorContentBlocked
	case upstream.ErrBadParams:
		err.Class = port.ErrorBadParams
	case upstream.ErrAccountFault:
		err.Class = port.ErrorAccountFault
		err.AccountRestricted = upstream.IsAccountRestricted(body)
	case upstream.ErrChannelRefused:
		err.Class = port.ErrorChannelRejected
	case upstream.ErrModelBlocked:
		err.Class = port.ErrorModelUnavailable
		err.ModelBlockReason = upstream.ModelBlockReasonFor(body)
	case upstream.ErrWafBlock:
		err.Class = port.ErrorWAFBlocked
	case upstream.ErrPromptTooLong:
		err.Class = port.ErrorPromptTooLong
	case upstream.ErrImageInvalid:
		err.Class = port.ErrorInvalidImage
	case upstream.ErrUpstreamBusy:
		err.Class = port.ErrorCapacityFull
	case upstream.ErrClient:
		err.Class = port.ErrorClientError
	default:
		err.Class = port.ErrorNone
	}
	return err
}

// classifyHTTPError 按请求模型选择平台分类器。Registry 存在但适配器没有实现
// ErrorClassifier 时回落旧路径；nil Registry 也保持旧行为。
func (h *Handler) classifyHTTPError(selector string, status int, body []byte, uerr *upstream.Error) port.PlatformError {
	retryAfter := time.Duration(0)
	if uerr != nil {
		status = uerr.Status
		retryAfter = uerr.RetryAfter
	}
	if h.cfg.Adapters != nil {
		if classifier, ok := h.cfg.Adapters.ErrorClassifierForModel(selector); ok {
			return classifier.ClassifyHTTP(status, body, retryAfter)
		}
	}
	kind := upstream.Classify(status, string(body))
	if uerr != nil {
		// 既有链路把上游分类信封视为权威；兼容路径不重新猜测。
		kind = uerr.Kind
	}
	return legacyPlatformError(kind, status, string(body), retryAfter)
}

// classifyFrameError 按请求模型选择平台分类器处理 SSE error 帧。
func (h *Handler) classifyFrameError(selector string, payload []byte) port.PlatformError {
	if h.cfg.Adapters != nil {
		if classifier, ok := h.cfg.Adapters.ErrorClassifierForModel(selector); ok {
			return classifier.ClassifyFrame(payload)
		}
	}
	return legacyPlatformError(upstream.FrameKind(string(payload)), 0, string(payload), 0)
}

// platformHintContext 是中性 hint 上下文，仅错误路径读取模型目录缓存。
func (h *Handler) platformHintContext(bareModel string, hasImage bool) port.HintContext {
	ctx := port.HintContext{Model: bareModel, HasImage: hasImage}
	if bareModel == "" {
		return ctx
	}
	for _, mi := range cachedModelsSnapshot() {
		if mi.ID == bareModel {
			ctx.ModelInCatalog = true
			ctx.ModelSupportsImages = mi.SupportsImages
			return ctx
		}
	}
	return ctx
}

// platformHintOf 优先使用命中适配器的 hint 能力。nil Registry 回落旧
// WorkBuddy hint；已注入 Registry 但未实现 ErrorHinter 的平台不伪造提示。
func (h *Handler) platformHintOf(selector string, err port.PlatformError, body []byte, bareModel string, hasImage bool) string {
	ctx := h.platformHintContext(bareModel, hasImage)
	if h.cfg.Adapters != nil {
		if hinter, ok := h.cfg.Adapters.ErrorHinterForModel(selector); ok {
			return hinter.Hint(err, body, ctx)
		}
		return ""
	}
	msg := string(body)
	if msg == "" {
		msg = err.Message
	}
	kind := upstream.Classify(err.Status, msg)
	if err.Status == 0 {
		kind = upstream.FrameKind(msg)
	}
	return upstream.GatewayHint(kind, msg, upstream.HintContext{
		Model:               ctx.Model,
		HasImage:            ctx.HasImage,
		ModelSupportsImages: ctx.ModelSupportsImages,
		ModelInCatalog:      ctx.ModelInCatalog,
	})
}
