package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func testConfig(urls ...string) Config {
	cfg := Config{Listen: ":7863"}
	for i, u := range urls {
		cfg.Adapters = append(cfg.Adapters, AdapterConfig{ID: fmt.Sprintf("p%d", i), URL: u, Default: i == 0, ServiceToken: "svc"})
	}
	return cfg
}

func TestConfigValidateAndDefault(t *testing.T) {
	if err := (Config{Listen: ":7863"}).Validate(); err == nil {
		t.Fatal("empty adapters must fail")
	}
	cfg := testConfig("http://127.0.0.1:1", "http://127.0.0.1:2")
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.DefaultAdapter().ID; got != "p0" {
		t.Fatalf("default=%q want p0", got)
	}
	cfg.Adapters[1].Default = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("multiple defaults must fail")
	}
	bad := testConfig("http://127.0.0.1:1")
	bad.Adapters[0].ID = "cn:workbuddy"
	if err := bad.Validate(); err == nil {
		t.Fatal("adapter id with colon must fail")
	}
}

func TestGatewayReadyzUsesNeutralAdapterLivez(t *testing.T) {
	var gotPath, gotToken string
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get(serviceTokenHead)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok"}`)
	}))
	defer adapter.Close()
	g, err := New(testConfig(adapter.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz code=%d body=%s", rec.Code, rec.Body)
	}
	if gotPath != "/livez" || gotToken != "svc" {
		t.Fatalf("path=%q token=%q", gotPath, gotToken)
	}
}

func TestGatewayDefaultRouteInjectsServiceTokenAndPreservesAuthorization(t *testing.T) {
	var gotToken, gotAuth, gotPlatform, gotBody string
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get(serviceTokenHead)
		gotAuth = r.Header.Get("Authorization")
		gotPlatform = r.Header.Get(platformHeader)
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"ok\":true}\n\n")
	}))
	defer adapter.Close()
	g, err := New(testConfig(adapter.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"cn:m","messages":[]}`))
	req.Header.Set("Authorization", "Bearer client-key")
	req.Header.Set(serviceTokenHead, "client-spoof")
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "data: {\"ok\":true}\n\n" {
		t.Fatalf("response=%d %q", rec.Code, rec.Body)
	}
	if gotToken != "svc" || gotAuth != "Bearer client-key" || gotPlatform != "p0" || gotBody != `{"model":"cn:m","messages":[]}` {
		t.Fatalf("token=%q auth=%q platform=%q body=%q", gotToken, gotAuth, gotPlatform, gotBody)
	}
}

func TestGatewayExplicitPlatformPrefixRoutesAndStripsModel(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	newAdapter := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			got[id] = payload.Model
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"adapter":%q}`, id)
		}))
	}
	a0 := newAdapter("p0")
	defer a0.Close()
	a1 := newAdapter("p1")
	defer a1.Close()
	g, err := New(testConfig(a0.URL, a1.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"p1:cn:gpt","messages":[]}`))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"adapter":"p1"}` {
		t.Fatalf("response=%d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["p0"] != "" || got["p1"] != "cn:gpt" {
		t.Fatalf("routed models=%v", got)
	}
}

func TestGatewayAggregatesAndDeduplicatesModels(t *testing.T) {
	a0 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"b","owned_by":"p0"},{"id":"a","owned_by":"p0"}]}`)
	}))
	defer a0.Close()
	a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"a","owned_by":"p1"},{"id":"c","owned_by":"p1"}]}`)
	}))
	defer a1.Close()
	g, err := New(testConfig(a0.URL, a1.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var payload struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 3 || payload.Data[0]["id"] != "a" || payload.Data[1]["id"] != "b" || payload.Data[2]["id"] != "c" {
		t.Fatalf("models=%v", payload.Data)
	}
	if payload.Data[0]["owned_by"] != "p0" {
		t.Fatalf("dedupe must keep first adapter: %v", payload.Data[0])
	}
}

func TestGatewayAPIKeyAndAdapterFailure(t *testing.T) {
	g, err := New(Config{Listen: ":7863", APIKey: "secret", Adapters: []AdapterConfig{{ID: "p0", URL: "http://127.0.0.1:1", Default: true}}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized code=%d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "adapter_unavailable") {
		t.Fatalf("adapter failure=%d %s", rec.Code, rec.Body)
	}
}

func TestGatewayStreamsSSEBeforeAdapterCompletes(t *testing.T) {
	release := make(chan struct{})
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-release
		fmt.Fprint(w, "data: second\n\n")
	}))
	defer adapter.Close()
	g, err := New(testConfig(adapter.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	srv := httptest.NewServer(g.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first chunk=%q err=%v", line, err)
	}
	close(release)
	rest, _ := io.ReadAll(reader)
	if !strings.Contains(string(rest), "data: second") {
		t.Fatalf("missing second chunk: %q", rest)
	}
}
