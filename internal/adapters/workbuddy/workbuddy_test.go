package workbuddy

import (
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/adapter"
	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
)

// TestResolveModelMatchesLegacyMatrix 锁定旧 resolveModelDetail 的全部行为：
// 裸名、cn/global 显式前缀、未知前缀整体视为裸名、空串、空模型、冒号模型、
// 嵌套冒号与大小写敏感。任何一项变化都意味着线上模型路由语义被改写。
func TestResolveModelMatchesLegacyMatrix(t *testing.T) {
	a := New()
	tests := []struct {
		name         string
		selector     string
		wantRoute    string
		wantModel    string
		wantExplicit bool
	}{
		{"bare", "glm-5.2", "cn", "glm-5.2", false},
		{"explicit cn", "cn:glm-5.2", "cn", "glm-5.2", true},
		{"explicit global", "global:gpt-5.4", "global", "gpt-5.4", true},
		{"unknown prefix is bare", "xx:yy", "cn", "xx:yy", false},
		{"unknown prefix with colon payload is bare", "xx:cn:yy", "cn", "xx:cn:yy", false},
		{"empty model", "", "cn", "", false},
		{"explicit cn empty model", "cn:", "cn", "", true},
		{"explicit global empty model", "global:", "global", "", true},
		{"colon only", ":", "cn", ":", false},
		{"leading colon", ":glm", "cn", ":glm", false},
		{"uppercase prefix is bare", "CN:glm", "cn", "CN:glm", false},
		{"mixed case global is bare", "Global:gpt", "cn", "Global:gpt", false},
		{"nested cn under global", "global:cn:m", "global", "cn:m", true},
		{"nested global under cn", "cn:global:m", "cn", "global:m", true},
		{"space prefix is bare", " cn:m", "cn", " cn:m", false},
		{"trailing colon in bare", "glm:", "cn", "glm:", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, ok := a.ResolveModel(tt.selector)
			if !ok {
				t.Fatalf("ResolveModel(%q) not resolved", tt.selector)
			}
			if res.Platform != PlatformID {
				t.Errorf("platform=%q want %q", res.Platform, PlatformID)
			}
			if res.Route != tt.wantRoute || res.Model != tt.wantModel || res.Explicit != tt.wantExplicit {
				t.Errorf("ResolveModel(%q)=%+v want route=%q model=%q explicit=%v",
					tt.selector, res, tt.wantRoute, tt.wantModel, tt.wantExplicit)
			}
		})
	}
}

func TestAdapterIdentity(t *testing.T) {
	a := New()
	if a.ID() != "workbuddy" {
		t.Errorf("ID=%q want workbuddy", a.ID())
	}
	if a.DisplayName() != "WorkBuddy" {
		t.Errorf("DisplayName=%q want WorkBuddy", a.DisplayName())
	}
	if a.Version() == "" {
		t.Error("default Version must not be empty")
	}
	if a.OwnedBy() != "workbuddy" {
		t.Errorf("OwnedBy=%q want workbuddy", a.OwnedBy())
	}
	if got := NewWithVersion("1.13.0-panel").Version(); got != "1.13.0-panel" {
		t.Errorf("NewWithVersion Version=%q want 1.13.0-panel", got)
	}
	if got := NewWithVersion("").Version(); got != DefaultVersion {
		t.Errorf("NewWithVersion(empty) Version=%q want %q", got, DefaultVersion)
	}
}

func TestPublicModelID(t *testing.T) {
	a := New()
	tests := []struct {
		route string
		model string
		want  string
	}{
		{"cn", "glm-5.2", "cn:glm-5.2"},
		{"global", "gpt-5.4", "global:gpt-5.4"},
		{"cn", "", "cn:"},
		{"global", "cn:nested", "global:cn:nested"},
	}
	for _, tt := range tests {
		if got := a.PublicModelID(tt.route, tt.model); got != tt.want {
			t.Errorf("PublicModelID(%q,%q)=%q want %q", tt.route, tt.model, got, tt.want)
		}
	}
}

// TestRegistryIntegration 验证装配层默认适配器与平台前缀行为：
// 未知前缀必须整体交给 WorkBuddy 按旧规则处理，不能猜测成平台。
func TestRegistryIntegration(t *testing.T) {
	r, err := adapter.NewRegistry(PlatformID)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := r.Register(NewWithVersion("test")); err != nil {
		t.Fatalf("Register: %v", err)
	}
	tests := []struct {
		selector     string
		wantPlatform string
		wantRoute    string
		wantModel    string
		wantExplicit bool
	}{
		{"glm-5.2", PlatformID, "cn", "glm-5.2", false},
		{"cn:glm-5.2", PlatformID, "cn", "glm-5.2", true},
		{"global:gpt", PlatformID, "global", "gpt", true},
		{"xx:yy", PlatformID, "cn", "xx:yy", false},
		{"workbuddy:cn:glm", PlatformID, "cn", "glm", true},
		{"workbuddy:xx:yy", PlatformID, "cn", "xx:yy", false},
		{"other:cn:glm", PlatformID, "cn", "other:cn:glm", false},
	}
	for _, tt := range tests {
		platform, res, ok := r.ResolveModel(tt.selector)
		if !ok {
			t.Fatalf("ResolveModel(%q) not resolved", tt.selector)
		}
		if platform != tt.wantPlatform || res.Platform != tt.wantPlatform {
			t.Errorf("%q platform=(%q,%q) want %q", tt.selector, platform, res.Platform, tt.wantPlatform)
		}
		if res.Route != tt.wantRoute || res.Model != tt.wantModel || res.Explicit != tt.wantExplicit {
			t.Errorf("%q resolution=%+v want route=%q model=%q explicit=%v",
				tt.selector, res, tt.wantRoute, tt.wantModel, tt.wantExplicit)
		}
	}
}

var _ port.Adapter = (*Adapter)(nil)
