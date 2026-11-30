// Package workbuddy 实现 WorkBuddy 平台的模型与错误适配器。
//
// 聊天转发与 SSE 传输仍由既有 upstream 链路承担；本包负责模型选择器、
// 公开模型身份，以及 HTTP/SSE 错误分类和 gateway_hint 的平台边界。
package workbuddy

import (
	"strings"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
)

const (
	// PlatformID 是 Registry 中的适配器 ID与模型解析结果的平台标识。
	PlatformID = "workbuddy"
	// DisplayName 是管理面展示名。
	DisplayName = "WorkBuddy"
	// DefaultVersion 是未注入应用版本时的适配器契约版本。
	DefaultVersion = "1"
)

// Adapter 是 WorkBuddy 的 port.Adapter 实现（无状态，可并发使用）。
type Adapter struct {
	version string
}

// New 使用默认版本创建适配器。
func New() *Adapter { return NewWithVersion(DefaultVersion) }

// NewWithVersion 使用指定版本创建适配器；空版本回退 DefaultVersion。
// 装配层通常注入 appVersion，便于诊断时看到实际二进制版本。
func NewWithVersion(version string) *Adapter {
	if version == "" {
		version = DefaultVersion
	}
	return &Adapter{version: version}
}

// ID 实现 port.Adapter。
func (a *Adapter) ID() string { return PlatformID }

// DisplayName 实现 port.Adapter。
func (a *Adapter) DisplayName() string { return DisplayName }

// Version 实现 port.Adapter。
func (a *Adapter) Version() string { return a.version }

// ResolveModel 复刻旧 resolveModelDetail 的全部语义：
//
//	取第一个 ":"，前段恰为 "cn"/"global" 才剥离；否则整体视为裸名，
//	route=cn、Explicit=false。大小写敏感，空串/冒号/嵌套冒号均不特殊处理。
func (a *Adapter) ResolveModel(selector string) (port.ModelResolution, bool) {
	idx := strings.IndexByte(selector, ':')
	if idx < 0 {
		return port.ModelResolution{
			Platform: PlatformID,
			Route:    "cn",
			Model:    selector,
			Explicit: false,
		}, true
	}
	prefix := selector[:idx]
	if prefix != "cn" && prefix != "global" {
		return port.ModelResolution{
			Platform: PlatformID,
			Route:    "cn",
			Model:    selector,
			Explicit: false,
		}, true
	}
	return port.ModelResolution{
		Platform: PlatformID,
		Route:    prefix,
		Model:    selector[idx+1:],
		Explicit: true,
	}, true
}

// PublicModelID 返回旧 /v1/models 的公开 ID 前缀形态。
func (a *Adapter) PublicModelID(route, model string) string {
	return route + ":" + model
}

// OwnedBy 返回旧 /v1/models 的 owned_by 值。
func (a *Adapter) OwnedBy() string { return "workbuddy" }
