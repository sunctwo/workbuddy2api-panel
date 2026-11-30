// Package gateway 实现平台无关的 HTTP 微服务网关。
//
// 网关只负责 API Key、平台路由、SSE 透明转发、模型聚合和健康检查；不依赖
// upstream、auth 或任何具体平台适配器实现。平台协议与凭证由 adapter 服务持有。
package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// Config 是网关配置。旧 config.json 可保持不变，微服务部署使用独立 gateway.json。
type Config struct {
	Listen   string          `json:"listen"`
	APIKey   string          `json:"api_key"`
	Adapters []AdapterConfig `json:"adapters"`
}

// AdapterConfig 描述一个平台适配器服务。
type AdapterConfig struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	ServiceToken string `json:"service_token"`
	Default      bool   `json:"default"`
}

// Load 读取网关配置；文件不存在时使用本地单适配器默认值，方便与旧部署共存。
func Load(path string) (Config, error) {
	cfg := Config{
		Listen: ":7863",
		Adapters: []AdapterConfig{{
			ID:      "workbuddy",
			URL:     "http://127.0.0.1:7864",
			Default: true,
		}},
	}
	if strings.TrimSpace(path) != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return Config{}, fmt.Errorf("read gateway config: %w", err)
			}
		} else if err := json.Unmarshal(raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse gateway config: %w", err)
		}
	}
	if v := os.Getenv("WB2A_GATEWAY_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := os.Getenv("WB2A_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if v := os.Getenv("WB2A_GATEWAY_ADAPTER_URL"); v != "" {
		if len(cfg.Adapters) == 0 {
			cfg.Adapters = []AdapterConfig{{ID: "workbuddy", Default: true}}
		}
		cfg.Adapters[0].URL = v
	}
	if v := os.Getenv("WB2A_GATEWAY_SERVICE_TOKEN"); v != "" {
		for i := range cfg.Adapters {
			cfg.Adapters[i].ServiceToken = v
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 校验监听地址、适配器 ID/URL 与默认适配器唯一性。
func (c Config) Validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return errors.New("gateway: listen must not be empty")
	}
	if len(c.Adapters) == 0 {
		return errors.New("gateway: at least one adapter is required")
	}
	seen := make(map[string]bool, len(c.Adapters))
	defaults := 0
	for i, a := range c.Adapters {
		id := strings.TrimSpace(a.ID)
		if id == "" {
			return fmt.Errorf("gateway: adapter[%d] has empty id", i)
		}
		if strings.ContainsAny(id, ": \t\r\n") {
			return fmt.Errorf("gateway: adapter[%d] id %q must not contain colon or whitespace", i, id)
		}
		if seen[id] {
			return fmt.Errorf("gateway: duplicate adapter id %q", id)
		}
		seen[id] = true
		u, err := url.Parse(a.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("gateway: adapter %q has invalid url %q", id, a.URL)
		}
		if a.Default {
			defaults++
		}
	}
	if defaults > 1 {
		return errors.New("gateway: multiple default adapters configured")
	}
	return nil
}

// DefaultAdapter 返回默认适配器；未显式标记时使用第一个。
func (c Config) DefaultAdapter() AdapterConfig {
	for _, a := range c.Adapters {
		if a.Default {
			return a
		}
	}
	return c.Adapters[0]
}

// Adapter 按 ID 查找适配器。
func (c Config) Adapter(id string) (AdapterConfig, bool) {
	for _, a := range c.Adapters {
		if a.ID == id {
			return a, true
		}
	}
	return AdapterConfig{}, false
}
