// Package port 定义平台无关的模型与错误适配契约。
//
// 本包只包含接口与值对象，不得依赖 upstream、auth 或任何具体平台实现；
// 具体平台通过 internal/adapters/<platform> 实现，装配层通过
// internal/adapter.Registry 注册并按选择器解析。
package port

// ModelResolution 是一次模型选择器的解析结果。
//
// Platform 由 Registry 填充为命中的适配器 ID；Route 是平台内路由域
// （WorkBuddy 当前为 cn/global）；Model 是出站、选号与账本使用的裸模型名；
// Explicit 表示调用方是否显式写出了路由前缀。
type ModelResolution struct {
	Platform string
	Route    string
	Model    string
	Explicit bool
}

// Adapter 是平台适配器暴露给核心中转的最小模型契约。
//
// 错误分类与提示是可选能力，分别由 ErrorClassifier/ErrorHinter 声明；
// 聊天转发与 SSE 传输仍由既有 upstream 链路承担，后续阶段再扩展本接口。
type Adapter interface {
	ID() string
	DisplayName() string
	Version() string
	ResolveModel(selector string) (ModelResolution, bool)
	PublicModelID(route, model string) string
	OwnedBy() string
}
