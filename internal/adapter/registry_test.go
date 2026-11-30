package adapter

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
)

// fakeAdapter 是最小 port.Adapter 测试桩：解析规则由 resolve 注入，
// 便于精确断言 Registry 选择了哪个适配器、传入了什么选择器。
type fakeAdapter struct {
	id      string
	display string
	version string
	resolve func(selector string) (port.ModelResolution, bool)
	public  func(route, model string) string
	ownedBy string
}

func (f *fakeAdapter) ID() string          { return f.id }
func (f *fakeAdapter) DisplayName() string { return f.display }
func (f *fakeAdapter) Version() string     { return f.version }
func (f *fakeAdapter) ResolveModel(selector string) (port.ModelResolution, bool) {
	if f.resolve == nil {
		return port.ModelResolution{}, false
	}
	return f.resolve(selector)
}
func (f *fakeAdapter) PublicModelID(route, model string) string {
	if f.public == nil {
		return route + ":" + model
	}
	return f.public(route, model)
}
func (f *fakeAdapter) OwnedBy() string {
	if f.ownedBy == "" {
		return f.id
	}
	return f.ownedBy
}

func resolveWith(prefix string) func(string) (port.ModelResolution, bool) {
	return func(selector string) (port.ModelResolution, bool) {
		return port.ModelResolution{Route: "route", Model: prefix + "(" + selector + ")", Explicit: false}, true
	}
}

func mustRegistry(t *testing.T, defaultID string) *Registry {
	t.Helper()
	r, err := NewRegistry(defaultID)
	if err != nil {
		t.Fatalf("NewRegistry(%q): %v", defaultID, err)
	}
	return r
}

func mustRegister(t *testing.T, r *Registry, a port.Adapter) {
	t.Helper()
	if err := r.Register(a); err != nil {
		t.Fatalf("Register(%q): %v", a.ID(), err)
	}
}

func TestNewRegistryRejectsEmptyDefault(t *testing.T) {
	for _, id := range []string{"", "   ", "\t\n"} {
		if r, err := NewRegistry(id); err == nil || r != nil {
			t.Errorf("NewRegistry(%q) = (%v, %v), want (nil, error)", id, r, err)
		}
	}
}

func TestRegistryRegisterRejectsNilEmptyAndDuplicate(t *testing.T) {
	r := mustRegistry(t, "default")
	var nilAdapter port.Adapter
	if err := r.Register(nilAdapter); err == nil {
		t.Error("Register(nil) want error")
	}
	if err := r.Register(&fakeAdapter{id: ""}); err == nil {
		t.Error("Register(empty ID) want error")
	}
	if err := r.Register(&fakeAdapter{id: "   "}); err == nil {
		t.Error("Register(blank ID) want error")
	}

	mustRegister(t, r, &fakeAdapter{id: "default"})
	if err := r.Register(&fakeAdapter{id: "default"}); err == nil {
		t.Error("duplicate ID want error")
	}
}

func TestRegistryGetAndListAreStableSnapshots(t *testing.T) {
	r := mustRegistry(t, "default")
	first := &fakeAdapter{id: "default", display: "Default", version: "v1"}
	second := &fakeAdapter{id: "other", display: "Other", version: "v2"}
	mustRegister(t, r, first)
	mustRegister(t, r, second)

	got, ok := r.Get("other")
	if !ok || got != second {
		t.Fatalf("Get(other) = (%v, %v), want second adapter", got, ok)
	}
	if _, ok := r.Get("missing"); ok {
		t.Error("Get(missing) should return false")
	}

	list := r.List()
	want := []Descriptor{
		{ID: "default", DisplayName: "Default", Version: "v1"},
		{ID: "other", DisplayName: "Other", Version: "v2"},
	}
	if len(list) != len(want) {
		t.Fatalf("List len=%d want %d", len(list), len(want))
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("List[%d]=%+v want %+v", i, list[i], want[i])
		}
	}
	list[0].ID = "mutated"
	if got, _ := r.Get("default"); got != first {
		t.Fatal("List must return a copy, not the registry's adapter")
	}
	if again := r.List(); again[0].ID != "default" {
		t.Errorf("List descriptor mutated through snapshot: %+v", again[0])
	}
}

func TestRegistryResolveModelSelectsByExactPrefix(t *testing.T) {
	r := mustRegistry(t, "default")
	def := &fakeAdapter{id: "default", resolve: resolveWith("default")}
	other := &fakeAdapter{id: "other", resolve: resolveWith("other")}
	mustRegister(t, r, def)
	mustRegister(t, r, other)

	tests := []struct {
		name      string
		selector  string
		wantPlat  string
		wantModel string
	}{
		{"bare goes to default", "plain", "default", "default(plain)"},
		{"unknown route prefix goes to default whole", "cn:glm-5.2", "default", "default(cn:glm-5.2)"},
		{"unknown platform prefix goes to default whole", "unknown:x:y", "default", "default(unknown:x:y)"},
		{"registered prefix stripped", "other:plain", "other", "other(plain)"},
		{"registered prefix keeps nested colon", "other:cn:glm", "other", "other(cn:glm)"},
		{"registered empty remainder", "other:", "other", "other()"},
		{"leading colon stays default whole", ":x", "default", "default(:x)"},
		{"prefix matching is case sensitive", "OTHER:x", "default", "default(OTHER:x)"},
		{"empty selector goes to default", "", "default", "default()"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			platform, res, ok := r.ResolveModel(tt.selector)
			if !ok {
				t.Fatalf("ResolveModel(%q) not resolved", tt.selector)
			}
			if platform != tt.wantPlat || res.Platform != tt.wantPlat {
				t.Errorf("platform=(%q,%q) want %q", platform, res.Platform, tt.wantPlat)
			}
			if res.Model != tt.wantModel {
				t.Errorf("model=%q want %q", res.Model, tt.wantModel)
			}
		})
	}
}

func TestRegistryResolveModelFailurePaths(t *testing.T) {
	t.Run("default not registered", func(t *testing.T) {
		r := mustRegistry(t, "default")
		mustRegister(t, r, &fakeAdapter{id: "other", resolve: resolveWith("other")})
		// 显式平台前缀仍可解析；裸名/未知前缀依赖默认适配器，未注册则失败。
		if platform, _, ok := r.ResolveModel("other:x"); !ok || platform != "other" {
			t.Fatalf("explicit platform without default = (%q,%v), want other,true", platform, ok)
		}
		if platform, res, ok := r.ResolveModel("plain"); ok {
			t.Fatalf("bare without default = (%q,%+v,true), want false", platform, res)
		}
	})

	t.Run("adapter declines", func(t *testing.T) {
		r := mustRegistry(t, "default")
		mustRegister(t, r, &fakeAdapter{
			id: "default",
			resolve: func(string) (port.ModelResolution, bool) {
				return port.ModelResolution{}, false
			},
		})
		platform, res, ok := r.ResolveModel("x")
		if ok || platform != "" || res != (port.ModelResolution{}) {
			t.Fatalf("declined resolution = (%q,%+v,%v), want zero,false", platform, res, ok)
		}
	})
}

func TestRegistryConcurrentRegisterAndRead(t *testing.T) {
	r := mustRegistry(t, "default")
	mustRegister(t, r, &fakeAdapter{id: "default", resolve: resolveWith("default")})

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers * 3)
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("adapter-%02d", i)
		go func() {
			defer wg.Done()
			if err := r.Register(&fakeAdapter{id: id, resolve: resolveWith(id)}); err != nil {
				t.Errorf("Register(%q): %v", id, err)
			}
		}()
		go func() {
			defer wg.Done()
			_, _, _ = r.ResolveModel(id + ":model")
		}()
		go func() {
			defer wg.Done()
			_ = r.List()
		}()
	}
	wg.Wait()
	if got := len(r.List()); got != workers+1 {
		t.Fatalf("List len=%d want %d", got, workers+1)
	}
}

func TestRegistryErrorsAreWrapped(t *testing.T) {
	r := mustRegistry(t, "default")
	mustRegister(t, r, &fakeAdapter{id: "dup"})
	err := r.Register(&fakeAdapter{id: "dup"})
	if err == nil || !errors.Is(err, errDuplicateID) {
		t.Fatalf("duplicate error=%v, want wrapped errDuplicateID", err)
	}
	if !strings.Contains(err.Error(), "dup") {
		t.Errorf("duplicate error should name the ID: %v", err)
	}
}

type capabilityAdapter struct {
	*fakeAdapter
	class port.ErrorClass
}

func (a *capabilityAdapter) ClassifyHTTP(int, []byte, time.Duration) port.PlatformError {
	return port.PlatformError{Class: a.class}
}
func (a *capabilityAdapter) ClassifyFrame([]byte) port.PlatformError {
	return port.PlatformError{Class: a.class}
}
func (a *capabilityAdapter) Hint(port.PlatformError, []byte, port.HintContext) string {
	return "hint:" + a.id
}

func TestRegistrySelectsErrorCapabilitiesByModel(t *testing.T) {
	r := mustRegistry(t, "default")
	def := &capabilityAdapter{fakeAdapter: &fakeAdapter{id: "default", resolve: resolveWith("default")}, class: port.ErrorClientError}
	other := &capabilityAdapter{fakeAdapter: &fakeAdapter{id: "other", resolve: resolveWith("other")}, class: port.ErrorRateLimited}
	mustRegister(t, r, def)
	mustRegister(t, r, other)

	for selector, want := range map[string]port.ErrorClass{
		"plain":     port.ErrorClientError,
		"cn:glm":    port.ErrorClientError,
		"other:x":   port.ErrorRateLimited,
		"unknown:x": port.ErrorClientError,
	} {
		classifier, ok := r.ErrorClassifierForModel(selector)
		if !ok {
			t.Fatalf("ErrorClassifierForModel(%q) missing", selector)
		}
		if got := classifier.ClassifyHTTP(400, nil, 0).Class; got != want {
			t.Errorf("selector=%q class=%v want %v", selector, got, want)
		}
		hinter, ok := r.ErrorHinterForModel(selector)
		if !ok {
			t.Fatalf("ErrorHinterForModel(%q) missing", selector)
		}
		wantHint := "hint:default"
		if want == port.ErrorRateLimited {
			wantHint = "hint:other"
		}
		if got := hinter.Hint(port.PlatformError{}, nil, port.HintContext{}); got != wantHint {
			t.Errorf("selector=%q hint=%q want %q", selector, got, wantHint)
		}
	}
}

func TestRegistryErrorCapabilitiesMissing(t *testing.T) {
	r := mustRegistry(t, "default")
	mustRegister(t, r, &fakeAdapter{id: "default", resolve: resolveWith("default")})
	if _, ok := r.ErrorClassifierForModel("x"); ok {
		t.Error("adapter without ErrorClassifier must report false")
	}
	if _, ok := r.ErrorHinterForModel("x"); ok {
		t.Error("adapter without ErrorHinter must report false")
	}
	var nilRegistry *Registry
	if _, ok := nilRegistry.ErrorClassifierForModel("x"); ok {
		t.Error("nil registry must report false")
	}
}
