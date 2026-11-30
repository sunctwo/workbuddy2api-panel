// Package adapter 提供平台无关适配器的注册表。
//
// Registry 只依赖 internal/port 契约，不感知任何具体平台的协议、凭证或
// upstream 类型；装配层负责注册适配器，核心链路按选择器解析。
package adapter

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
)

var (
	errNilAdapter  = errors.New("adapter: nil adapter")
	errEmptyID     = errors.New("adapter: empty adapter ID")
	errDuplicateID = errors.New("adapter: duplicate adapter ID")
)

// Descriptor 是适配器的只读元数据快照，供管理面/诊断展示。
type Descriptor struct {
	ID          string
	DisplayName string
	Version     string
}

// Registry 是线程安全的适配器注册表。
//
// defaultID 决定裸模型与未知前缀的兜底适配器；平台前缀只有在与已注册 ID
// 精确匹配（大小写敏感）时才会被剥离，否则选择器整体交给 default adapter
// 按自身规则处理，Registry 不做猜测。
type Registry struct {
	mu        sync.RWMutex
	defaultID string
	order     []string
	byID      map[string]port.Adapter
}

// NewRegistry 创建注册表。defaultID 为空（含纯空白）时构造失败。
func NewRegistry(defaultID string) (*Registry, error) {
	if strings.TrimSpace(defaultID) == "" {
		return nil, errors.New("adapter: default adapter ID must not be empty")
	}
	return &Registry{
		defaultID: defaultID,
		byID:      make(map[string]port.Adapter),
	}, nil
}

// Register 注册适配器。nil、空 ID 与重复 ID 均返回错误，且不改变注册表状态。
func (r *Registry) Register(a port.Adapter) error {
	if a == nil {
		return errNilAdapter
	}
	id := a.ID()
	if strings.TrimSpace(id) == "" {
		return errEmptyID
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[id]; exists {
		return fmt.Errorf("%w: %q", errDuplicateID, id)
	}
	r.byID[id] = a
	r.order = append(r.order, id)
	return nil
}

// Get 返回指定 ID 的适配器。
func (r *Registry) Get(id string) (port.Adapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.byID[id]
	return a, ok
}

// List 返回按注册顺序排列的描述符快照；调用方修改返回值不影响注册表。
func (r *Registry) List() []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Descriptor, 0, len(r.order))
	for _, id := range r.order {
		a := r.byID[id]
		if a == nil {
			continue
		}
		out = append(out, Descriptor{
			ID:          id,
			DisplayName: a.DisplayName(),
			Version:     a.Version(),
		})
	}
	return out
}

// ResolveModel 按选择器解析模型。
//
// 规则：
//   - 选择器首个冒号前恰为已注册适配器 ID → 剥离该前缀，交给对应适配器；
//   - 其余情况（无冒号、未知前缀、以冒号开头）→ 整个选择器交给 default adapter；
//   - 默认适配器未注册或适配器返回 false → ok=false。
//
// 返回的 resolution.Platform 始终由 Registry 填充为实际命中的适配器 ID。
func (r *Registry) ResolveModel(selector string) (string, port.ModelResolution, bool) {
	r.mu.RLock()
	defaultAdapter := r.byID[r.defaultID]
	target := defaultAdapter
	platform := r.defaultID
	input := selector
	if idx := strings.IndexByte(selector, ':'); idx > 0 {
		if candidate, ok := r.byID[selector[:idx]]; ok {
			target = candidate
			platform = selector[:idx]
			input = selector[idx+1:]
		}
	}
	r.mu.RUnlock()

	if target == nil {
		return "", port.ModelResolution{}, false
	}
	res, ok := target.ResolveModel(input)
	if !ok {
		return "", port.ModelResolution{}, false
	}
	res.Platform = platform
	return platform, res, true
}

// AdapterForModel 返回选择器实际命中的适配器；裸模型与未知前缀使用默认适配器。
func (r *Registry) AdapterForModel(selector string) (port.Adapter, bool) {
	if r == nil {
		return nil, false
	}
	platform, _, ok := r.ResolveModel(selector)
	if !ok {
		return nil, false
	}
	return r.Get(platform)
}

// ErrorClassifierForModel 返回命中适配器实现的可选错误分类能力。
func (r *Registry) ErrorClassifierForModel(selector string) (port.ErrorClassifier, bool) {
	a, ok := r.AdapterForModel(selector)
	if !ok {
		return nil, false
	}
	classifier, ok := a.(port.ErrorClassifier)
	return classifier, ok
}

// ErrorHinterForModel 返回命中适配器实现的可选错误提示能力。
func (r *Registry) ErrorHinterForModel(selector string) (port.ErrorHinter, bool) {
	a, ok := r.AdapterForModel(selector)
	if !ok {
		return nil, false
	}
	hinter, ok := a.(port.ErrorHinter)
	return hinter, ok
}
