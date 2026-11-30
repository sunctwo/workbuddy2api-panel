package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/httpauth"
)

const (
	ServiceName      = "wb2api-gateway"
	serviceTokenHead = "X-WB2A-Service-Token"
	platformHeader   = "X-WB2A-Platform"
)

// Gateway 是平台无关网关实例，可并发使用。
type Gateway struct {
	cfg       Config
	transport *http.Transport
	client    *http.Client
	proxies   map[string]*httputil.ReverseProxy
	mu        sync.RWMutex
}

// New 创建网关并校验配置。
func New(cfg Config) (*Gateway, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   false,
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableCompression:  true,
	}
	g := &Gateway{
		cfg:       cfg,
		transport: tr,
		client:    &http.Client{Transport: tr},
		proxies:   make(map[string]*httputil.ReverseProxy, len(cfg.Adapters)),
	}
	for _, a := range cfg.Adapters {
		g.proxies[a.ID] = &httputil.ReverseProxy{
			Director:      func(*http.Request) {}, // 目标 URL 已在 proxy 中按请求实例设置。
			Transport:     tr,
			FlushInterval: -1, // SSE 每帧立即下发，禁止中间缓冲。
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				log.Printf("gateway adapter=%s path=%s proxy error=%v", a.ID, r.URL.Path, err)
				writeJSON(w, http.StatusBadGateway, map[string]any{
					"error": map[string]any{
						"message": "platform adapter is unavailable",
						"type":    "api_error",
						"code":    "adapter_unavailable",
					},
				})
			},
		}
	}
	return g, nil
}

// Close 释放网关连接池。
func (g *Gateway) Close() { g.transport.CloseIdleConnections() }

// Handler 返回网关 HTTP handler。
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", g.healthz)
	mux.HandleFunc("GET /readyz", g.readyz)
	mux.HandleFunc("/", g.serve)
	return mux
}

func (g *Gateway) healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Service", ServiceName)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": ServiceName,
		"adapters": func() []string {
			ids := make([]string, 0, len(g.cfg.Adapters))
			for _, a := range g.cfg.Adapters {
				ids = append(ids, a.ID)
			}
			return ids
		}(),
	})
}

func (g *Gateway) readyz(w http.ResponseWriter, r *http.Request) {
	type result struct {
		id  string
		err error
	}
	results := make(chan result, len(g.cfg.Adapters))
	for _, a := range g.cfg.Adapters {
		go func(a AdapterConfig) {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinURL(a.URL, "/livez"), nil)
			if err != nil {
				results <- result{a.ID, err}
				return
			}
			setServiceToken(req, a.ServiceToken)
			resp, err := g.client.Do(req)
			if err != nil {
				results <- result{a.ID, err}
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 400 {
				results <- result{a.ID, fmt.Errorf("status %d", resp.StatusCode)}
				return
			}
			results <- result{a.ID, nil}
		}(a)
	}
	status := http.StatusOK
	details := make(map[string]string, len(g.cfg.Adapters))
	for range g.cfg.Adapters {
		res := <-results
		if res.err != nil {
			status = http.StatusServiceUnavailable
			details[res.id] = res.err.Error()
		} else {
			details[res.id] = "ok"
		}
	}
	w.Header().Set("X-Service", ServiceName)
	writeJSON(w, status, map[string]any{"status": http.StatusText(status), "service": ServiceName, "adapters": details})
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && g.cfg.APIKey != "" && !httpauth.VerifyBearer(r, g.cfg.APIKey) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"message": "missing or invalid API key", "type": "api_error", "code": "invalid_api_key"},
		})
		return
	}

	if r.URL.Path == "/v1/models" && r.Method == http.MethodGet && len(g.cfg.Adapters) > 1 {
		g.aggregateModels(w, r)
		return
	}

	adapter, body, err := g.route(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"message": err.Error(), "type": "api_error", "code": "invalid_platform"},
		})
		return
	}
	g.proxy(w, r, adapter, body)
}

// route 按显式 header、模型 platform 前缀或默认适配器选择目标。
// 只有显式 platform 前缀被剥离时才重写 body；默认路径保持请求字节原样。
func (g *Gateway) route(r *http.Request) (AdapterConfig, []byte, error) {
	if id := strings.TrimSpace(r.Header.Get(platformHeader)); id != "" {
		if a, ok := g.cfg.Adapter(id); ok {
			return a, nil, nil
		}
		return AdapterConfig{}, nil, fmt.Errorf("unknown platform %q", id)
	}
	if r.Method != http.MethodPost || (r.URL.Path != "/v1/chat/completions" && r.URL.Path != "/v1/search/messages") {
		return g.cfg.DefaultAdapter(), nil, nil
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return AdapterConfig{}, nil, fmt.Errorf("read request body: %w", err)
	}
	r.Body.Close()
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		// 畸形 JSON 交给适配器返回既有错误，网关不改变错误码。
		return g.cfg.DefaultAdapter(), raw, nil
	}
	model, _ := payload["model"].(string)
	for _, a := range g.cfg.Adapters {
		prefix := a.ID + ":"
		if strings.HasPrefix(model, prefix) {
			payload["model"] = strings.TrimPrefix(model, prefix)
			rewritten, err := json.Marshal(payload)
			if err != nil {
				return AdapterConfig{}, nil, fmt.Errorf("rewrite model: %w", err)
			}
			return a, rewritten, nil
		}
	}
	return g.cfg.DefaultAdapter(), raw, nil
}

func (g *Gateway) proxy(w http.ResponseWriter, r *http.Request, a AdapterConfig, body []byte) {
	g.mu.RLock()
	proxy := g.proxies[a.ID]
	g.mu.RUnlock()
	if proxy == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "adapter not found", "type": "api_error", "code": "adapter_unavailable"}})
		return
	}
	target, _ := url.Parse(a.URL)
	req := r.Clone(r.Context())
	req.URL.Scheme = target.Scheme
	req.URL.Host = target.Host
	req.URL.Path = singleJoiningSlash(target.Path, r.URL.Path)
	req.URL.RawPath = ""
	req.Host = target.Host
	req.Header = r.Header.Clone()
	setServiceToken(req, a.ServiceToken)
	req.Header.Set(platformHeader, a.ID)
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	proxy.ServeHTTP(w, req)
}

func (g *Gateway) aggregateModels(w http.ResponseWriter, r *http.Request) {
	type modelResponse struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}
	merged := modelResponse{Object: "list"}
	seen := make(map[string]bool)
	var firstErr error
	for _, a := range g.cfg.Adapters {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinURL(a.URL, "/v1/models"), nil)
		if err != nil {
			cancel()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if key := r.Header.Get("Authorization"); key != "" {
			req.Header.Set("Authorization", key)
		}
		setServiceToken(req, a.ServiceToken)
		resp, err := g.client.Do(req)
		if err != nil {
			cancel()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		cancel()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if firstErr == nil {
				firstErr = fmt.Errorf("adapter %s models status=%d", a.ID, resp.StatusCode)
			}
			continue
		}
		var mr modelResponse
		if err := json.Unmarshal(raw, &mr); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("adapter %s models: %w", a.ID, err)
			}
			continue
		}
		for _, model := range mr.Data {
			id, _ := model["id"].(string)
			if id != "" && seen[id] {
				continue
			}
			if id != "" {
				seen[id] = true
			}
			merged.Data = append(merged.Data, model)
		}
	}
	if len(merged.Data) == 0 && firstErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "no platform adapter returned models", "type": "api_error", "code": "adapter_unavailable"}})
		return
	}
	sort.Slice(merged.Data, func(i, j int) bool {
		ii, _ := merged.Data[i]["id"].(string)
		jj, _ := merged.Data[j]["id"].(string)
		return ii < jj
	})
	writeJSON(w, http.StatusOK, merged)
}

func setServiceToken(r *http.Request, token string) {
	if token == "" {
		r.Header.Del(serviceTokenHead)
		return
	}
	r.Header.Set(serviceTokenHead, token)
}

func joinURL(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	default:
		return a + b
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
