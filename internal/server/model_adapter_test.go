package server

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/adapter"
	"github.com/linguo2625469/workbuddy2api-panel/internal/adapters/workbuddy"
	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func testWorkBuddyRegistry(t *testing.T) *adapter.Registry {
	t.Helper()
	r, err := adapter.NewRegistry(workbuddy.PlatformID)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := r.Register(workbuddy.NewWithVersion("test")); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return r
}

// seedDynamicModels 固定 CN 模型目录缓存，避免 /v1/models 测试联网。
func seedDynamicModels(t *testing.T, infos ...upstream.ModelInfo) {
	t.Helper()
	reset := func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids = nil
		dynamicModelsCache.fetched = time.Time{}
		dynamicModelsCache.lastFail = time.Time{}
		dynamicModelsCache.Unlock()
	}
	reset()
	dynamicModelsCache.Lock()
	dynamicModelsCache.ids = infos
	dynamicModelsCache.fetched = time.Now()
	dynamicModelsCache.lastFail = time.Time{}
	dynamicModelsCache.Unlock()
	t.Cleanup(reset)
}

// TestResolveModelWithRegistryMatchesLegacy 逐项锁定 Registry 路径与旧
// resolveModelDetail 完全一致；nil Registry 必须回退同一矩阵。
func TestResolveModelWithRegistryMatchesLegacy(t *testing.T) {
	reg := testWorkBuddyRegistry(t)
	selectors := []string{
		"",
		"glm-5.2",
		"cn:glm-5.2",
		"global:gpt-5.4",
		"xx:yy",
		"xx:cn:yy",
		"cn:",
		"global:",
		":",
		":glm",
		"CN:glm",
		"Global:gpt",
		"global:cn:m",
		"cn:global:m",
		" cn:m",
		"glm:",
	}
	for _, selector := range selectors {
		wantRealm, wantBare, wantExplicit := resolveModelDetail(selector)
		for name, adapters := range map[string]*adapter.Registry{
			"registry": reg,
			"nil":      nil,
		} {
			realm, bare, explicit := resolveModelWithRegistry(adapters, selector)
			if realm != wantRealm || bare != wantBare || explicit != wantExplicit {
				t.Errorf("%s resolve(%q)=(%q,%q,%v) legacy=(%q,%q,%v)",
					name, selector, realm, bare, explicit, wantRealm, wantBare, wantExplicit)
			}
		}
	}
	// 导出面与 handler 共用同一规则，粘性闭包不会出现第二套解析。
	realm, bare, explicit := ResolveModelWithRegistry(reg, "global:gpt")
	if realm != "global" || bare != "gpt" || !explicit {
		t.Fatalf("ResolveModelWithRegistry=(%q,%q,%v) want global,gpt,true", realm, bare, explicit)
	}
	// 显式平台前缀是 Registry 新增能力（旧实现不认识），不属于旧行为回归矩阵：
	// 命中已注册 ID 时剥离平台前缀，再交给对应适配器按自身规则解析。
	for selector, want := range map[string][3]any{
		"workbuddy:cn:glm-5.2": {"cn", "glm-5.2", true},
		"workbuddy:xx:yy":      {"cn", "xx:yy", false},
	} {
		realm, bare, explicit := resolveModelWithRegistry(reg, selector)
		if realm != want[0] || bare != want[1] || explicit != want[2] {
			t.Errorf("registry platform prefix %q=(%q,%q,%v) want %v", selector, realm, bare, explicit, want)
		}
	}
}

// TestModelListIdentityMatchesLegacyWithRealRegistry 注入真实 WorkBuddy Adapter
// 后，/v1/models 的完整条目（含 id/owned_by）必须与 nil 回退逐字段一致。
func TestModelListIdentityMatchesLegacyWithRealRegistry(t *testing.T) {
	seedDynamicModels(t, upstream.ModelInfo{
		ID:            "glm-5.2",
		ContextWindow: 200000,
		MaxTokens:     8192,
	})
	up := newFakeUpstream(t, func(string) (int, string, bool) { return 500, `unused`, false })
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})

	legacy := NewHandler(Config{Pool: p, Upstream: up}).modelList()
	withRegistry := NewHandler(Config{
		Pool:     p,
		Upstream: up,
		Adapters: testWorkBuddyRegistry(t),
	}).modelList()

	if !reflect.DeepEqual(legacy, withRegistry) {
		t.Fatalf("modelList changed with WorkBuddy registry:\nlegacy=%#v\nregistry=%#v", legacy, withRegistry)
	}
	if len(legacy) != 1 {
		t.Fatalf("modelList len=%d want 1", len(legacy))
	}
	if legacy[0]["id"] != "cn:glm-5.2" || legacy[0]["owned_by"] != "workbuddy" {
		t.Fatalf("legacy identity=%v/%v want cn:glm-5.2/workbuddy", legacy[0]["id"], legacy[0]["owned_by"])
	}
	if legacy[0]["object"] != "model" || legacy[0]["created"] != 1753600000 {
		t.Errorf("base fields changed: %#v", legacy[0])
	}

	h := NewHandler(Config{Pool: p, Upstream: up, Adapters: testWorkBuddyRegistry(t)})
	id, ownedBy := h.modelPublicIdentity("global", "gpt-5.4")
	if id != "global:gpt-5.4" || ownedBy != "workbuddy" {
		t.Errorf("global identity=(%q,%q) want global:gpt-5.4/workbuddy", id, ownedBy)
	}
}

// identityAdapter 用与旧实现不同的公开身份，证明 modelList 确实走适配器，
// 而不是继续硬编码 "cn:"+id / "workbuddy"。
type identityAdapter struct{}

func (identityAdapter) ID() string          { return workbuddyAdapterID }
func (identityAdapter) DisplayName() string { return "Identity Fake" }
func (identityAdapter) Version() string     { return "test" }
func (identityAdapter) OwnedBy() string     { return "custom-owner" }
func (identityAdapter) PublicModelID(route, model string) string {
	return "custom-" + route + ":" + model
}
func (identityAdapter) ResolveModel(selector string) (port.ModelResolution, bool) {
	return port.ModelResolution{Platform: workbuddyAdapterID, Route: "cn", Model: selector}, true
}

func TestModelListPrefersInjectedAdapterIdentity(t *testing.T) {
	seedDynamicModels(t, upstream.ModelInfo{ID: "glm-5.2", ContextWindow: 200000})
	up := newFakeUpstream(t, func(string) (int, string, bool) { return 500, `unused`, false })
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})

	reg, err := adapter.NewRegistry(workbuddyAdapterID)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.Register(identityAdapter{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	h := NewHandler(Config{Pool: p, Upstream: up, Adapters: reg})
	list := h.modelList()
	if len(list) != 1 {
		t.Fatalf("modelList len=%d want 1", len(list))
	}
	if got := list[0]["id"]; got != "custom-cn:glm-5.2" {
		t.Errorf("id=%v want custom-cn:glm-5.2 (adapter PublicModelID)", got)
	}
	if got := list[0]["owned_by"]; got != "custom-owner" {
		t.Errorf("owned_by=%v want custom-owner (adapter OwnedBy)", got)
	}
}

// routingAdapter 把任意选择器映射到 global 域，用于证明 chat 解析走 Registry：
// 若仍走旧规则，裸名会落到 cn 域并选到 CN 账号。
type routingAdapter struct{}

func (routingAdapter) ID() string          { return workbuddyAdapterID }
func (routingAdapter) DisplayName() string { return "Routing Fake" }
func (routingAdapter) Version() string     { return "test" }
func (routingAdapter) OwnedBy() string     { return "workbuddy" }
func (routingAdapter) PublicModelID(route, model string) string {
	return route + ":" + model
}
func (routingAdapter) ResolveModel(string) (port.ModelResolution, bool) {
	return port.ModelResolution{
		Platform: workbuddyAdapterID,
		Route:    "global",
		Model:    "gpt-5.4",
		Explicit: false,
	}, true
}

func TestChatUsesInjectedRegistryResolution(t *testing.T) {
	var auths []string
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		auths = append(auths, authz)
		return 200, sseOK, true
	})
	p := testPoolWith(
		&auth.Auth{UID: "cn1", Domain: "www.codebuddy.cn", AccessToken: "at-cn", ExpiresAt: 9999999999},
		&auth.Auth{UID: "g1", Domain: "www.workbuddy.ai", AccessToken: "at-global", ExpiresAt: 9999999999},
	)
	reg, err := adapter.NewRegistry(workbuddyAdapterID)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.Register(routingAdapter{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	h := NewHandler(Config{Pool: p, Upstream: up, Adapters: reg})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"alias","messages":[]}`)))
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if len(auths) != 1 || auths[0] != "Bearer at-global" {
		t.Fatalf("upstream auths=%v want only global account", auths)
	}
}
