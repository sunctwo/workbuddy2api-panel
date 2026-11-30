package server

import (
	"strings"

	"github.com/linguo2625469/workbuddy2api-panel/internal/adapter"
)

// resolveModelDetail 解析模型名协议（PLAN D6），并区分「realm 是否由调用方显式写出」：
//
//	分布式前缀： "[realm:]model"
//
// 取第一个 ":"，前段恰为 "cn"/"global" 才剥离；否则视为裸名，realm=cn、bare=原串。
// 大小写敏感（前缀必须是精确的小写枚举）。bare 即出站/选号/账本使用的裸模型名。
//
// 第三个返回值 realmExplicit 供跨域回退（issue #135）判定：只有裸名（false）才允许
// 在首选域选不到号时改用另一域；显式 cn:/global: 前缀永不被回退改写。
func resolveModelDetail(model string) (realm, bare string, realmExplicit bool) {
	idx := strings.IndexByte(model, ':')
	if idx < 0 {
		return "cn", model, false
	}
	prefix := model[:idx]
	if prefix != "cn" && prefix != "global" {
		return "cn", model, false
	}
	return prefix, model[idx+1:], true
}

// resolveModel 是 resolveModelDetail 的两返回值形态（既有调用方语义零改动）。
func resolveModel(model string) (realm, bare string) {
	realm, bare, _ = resolveModelDetail(model)
	return realm, bare
}

// ResolveModel 是 resolveModel 的导出面（跨包调用）。
func ResolveModel(model string) (realm, bare string) { return resolveModel(model) }

// resolveModelWithRegistry 优先经平台适配器 Registry 解析模型选择器；
// Registry 为 nil、默认适配器缺失或适配器拒绝解析时，回退旧 resolveModelDetail，
// 保证现有测试与裸用路径零回归。
func resolveModelWithRegistry(adapters *adapter.Registry, model string) (realm, bare string, realmExplicit bool) {
	if adapters != nil {
		if _, res, ok := adapters.ResolveModel(model); ok {
			return res.Route, res.Model, res.Explicit
		}
	}
	return resolveModelDetail(model)
}

// ResolveModelWithRegistry 是 Registry 感知解析的导出面。
// cmd/server 的会话粘性闭包与 HTTP handler 共用本函数，避免两套解析规则漂移。
func ResolveModelWithRegistry(adapters *adapter.Registry, model string) (realm, bare string, realmExplicit bool) {
	return resolveModelWithRegistry(adapters, model)
}

// otherRealm 返回另一个选号域（"cn" ↔ "global"），供跨域回退使用。
func otherRealm(realm string) string {
	if realm == "global" {
		return "cn"
	}
	return "global"
}
