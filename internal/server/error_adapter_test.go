package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/adapter"
	"github.com/linguo2625469/workbuddy2api-panel/internal/adapters/workbuddy"
	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestClassifyHTTPErrorRegistryMatchesLegacy(t *testing.T) {
	reg := testWorkBuddyRegistry(t)
	cases := []struct {
		status int
		body   string
	}{
		{http.StatusPaymentRequired, ``},
		{http.StatusTooManyRequests, `{"code":6004,"msg":"将在 2026-12-01 18:33:27 UTC+8 重置"}`},
		{http.StatusUnauthorized, `{"code":12153,"msg":"Offline user session not found"}`},
		{http.StatusNotFound, `{"requestId":"11102","msg":"ok"}`},
		{http.StatusInternalServerError, `boom`},
		{http.StatusBadRequest, `unapproved channel`},
		{http.StatusBadRequest, `{"code":11101,"msg":"x"}`},
		{http.StatusBadRequest, `{"code":11140,"msg":"request illegal"}`},
		{http.StatusTooManyRequests, `{"code":14017,"msg":"trial not activated"}`},
		{http.StatusBadRequest, `{"code":"11-128","msg":"request illegal"}`},
		{http.StatusBadRequest, `{"code":11102,"msg":"service info not found"}`},
		{http.StatusForbidden, `Forbidden`},
		{http.StatusBadRequest, `{"code":11115,"msg":"prompt is too long"}`},
		{http.StatusBadRequest, `{"code":11135,"msg":"invalid_image_data"}`},
		{http.StatusTooManyRequests, `{"code":6021,"msg":"queue.full.title"}`},
		{http.StatusBadRequest, `bad request`},
	}
	for _, tc := range cases {
		kind := upstream.Classify(tc.status, tc.body)
		ue := &upstream.Error{Kind: kind, Status: tc.status, Msg: "truncated", RetryAfter: 17 * time.Second}
		legacy := NewHandler(Config{}).classifyHTTPError("glm-5.2", tc.status, []byte(tc.body), ue)
		withRegistry := NewHandler(Config{Adapters: reg}).classifyHTTPError("glm-5.2", tc.status, []byte(tc.body), ue)
		if !reflect.DeepEqual(legacy, withRegistry) {
			t.Errorf("status=%d body=%q\nlegacy=%+v\nregistry=%+v", tc.status, tc.body, legacy, withRegistry)
		}
	}
}

type policySnapshot struct {
	Disabled         bool
	Cooling          bool
	CoolKind         string
	SoftStreak       int
	ErrTotal         int64
	BreakerFails     int
	ConsecutiveFails int
	RateModels       []string
	ModelBlocked     bool
	ModelBlockCount  int
	ModelBlockReason string
}

func snapshotPolicy(p *pool.Pool) policySnapshot {
	st, _ := p.Status("u1")
	out := policySnapshot{
		Disabled:         st.Disabled,
		Cooling:          st.Cooling,
		CoolKind:         st.CoolKind,
		SoftStreak:       st.SoftStreak,
		ErrTotal:         st.ErrTotal,
		BreakerFails:     st.BreakerFails,
		ConsecutiveFails: st.ConsecutiveFails,
	}
	for _, m := range st.RateLimitedModels {
		out.RateModels = append(out.RateModels, m.Model)
	}
	mb := p.ModelBlockedForRealm("glm-5.2", "cn")
	out.ModelBlocked = mb.Blocked
	out.ModelBlockCount = mb.Count
	out.ModelBlockReason = mb.Reason
	return out
}

func TestApplyPlatformErrorPolicyMatchesLegacy(t *testing.T) {
	reg := testWorkBuddyRegistry(t)
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"hard credit", http.StatusPaymentRequired, ``},
		{"account rate", http.StatusTooManyRequests, `{"code":1,"msg":"rate limit"}`},
		{"model rate reset", http.StatusTooManyRequests, `{"code":6004,"msg":"将在 2026-12-01 18:33:27 UTC+8 重置"}`},
		{"waf", http.StatusForbidden, `Forbidden`},
		{"session", http.StatusUnauthorized, `{"code":12153,"msg":"Offline user session not found"}`},
		{"not found", http.StatusNotFound, `missing`},
		{"restricted", http.StatusBadRequest, `{"code":11140,"msg":"request illegal"}`},
		{"registration", http.StatusTooManyRequests, `{"code":14017,"msg":"trial not activated"}`},
		{"channel", http.StatusBadRequest, `{"code":"11-128","msg":"request illegal"}`},
		{"server", http.StatusInternalServerError, `boom`},
		{"content", http.StatusBadRequest, `unapproved channel`},
		{"prompt", http.StatusBadRequest, `{"code":11115,"msg":"prompt is too long"}`},
		{"image", http.StatusBadRequest, `{"code":11135,"msg":"invalid_image_data"}`},
		{"params", http.StatusBadRequest, `{"code":11101,"msg":"x"}`},
		{"busy", http.StatusTooManyRequests, `{"code":6021,"msg":"queue.full.title"}`},
		{"model 11102", http.StatusBadRequest, `{"code":11102,"msg":"service info not found"}`},
		{"model 11158", http.StatusBadRequest, `{"code":11158,"msg":"model is not allowed for user type"}`},
		{"client", http.StatusBadRequest, `bad request`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p1, p2 := pool.New(""), pool.New("")
			p1.Add(&auth.Auth{UID: "u1"})
			p2.Add(&auth.Auth{UID: "u1"})
			kind := upstream.Classify(tc.status, tc.body)
			ue := &upstream.Error{Kind: kind, Status: tc.status, Msg: tc.body, RetryAfter: 23 * time.Second}
			NewHandler(Config{Pool: p1}).applyErrorPolicy("u1", kind, tc.body, "glm-5.2", ue)
			perr := workbuddy.New().ClassifyHTTP(tc.status, []byte(tc.body), ue.RetryAfter)
			NewHandler(Config{Pool: p2, Adapters: reg}).applyPlatformErrorPolicy("u1", perr, "glm-5.2")
			if got, want := snapshotPolicy(p2), snapshotPolicy(p1); !reflect.DeepEqual(got, want) {
				t.Fatalf("policy mismatch\nregistry=%+v\nlegacy=%+v", got, want)
			}
		})
	}
}

func TestChatErrorResponsesMatchLegacyWithRegistry(t *testing.T) {
	reg := testWorkBuddyRegistry(t)
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"rate", http.StatusTooManyRequests, `{"code":1,"msg":"rate limit"}`},
		{"model", http.StatusBadRequest, `{"code":11102,"msg":"service info not found"}`},
		{"content", http.StatusBadRequest, `unapproved channel`},
		{"prompt", http.StatusBadRequest, `{"code":11115,"msg":"prompt is too long"}`},
		{"image", http.StatusBadRequest, `{"code":11135,"msg":"invalid_image_data"}`},
		{"params", http.StatusBadRequest, `{"code":11101,"msg":"x"}`},
		{"busy", http.StatusTooManyRequests, `{"code":6021,"msg":"queue.full.title"}`},
		{"server", http.StatusInternalServerError, `boom`},
		{"waf", http.StatusForbidden, `Forbidden`},
		{"session", http.StatusUnauthorized, `{"code":12153,"msg":"Offline user session not found"}`},
		{"credit", http.StatusPaymentRequired, `insufficient credits`},
		{"not found", http.StatusNotFound, `missing`},
		{"channel", http.StatusBadRequest, `{"code":"11-128","msg":"request illegal"}`},
		{"account", http.StatusBadRequest, `{"code":11140,"msg":"request illegal"}`},
		{"client", http.StatusBadRequest, `bad request`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := func(reg *adapter.Registry) *httptest.ResponseRecorder {
				up := newFakeUpstream(t, func(string) (int, string, bool) { return tc.status, tc.body, false })
				p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
				h := NewHandler(Config{Pool: p, Upstream: up, Adapters: reg, MaxRotate: 1, PromptMode: "custom"})
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
					strings.NewReader(`{"model":"glm-5.2","messages":[]}`)))
				return rec
			}
			legacy, withRegistry := run(nil), run(reg)
			if legacy.Code != withRegistry.Code || legacy.Body.String() != withRegistry.Body.String() {
				t.Fatalf("response changed\nlegacy=%d %s\nregistry=%d %s", legacy.Code, legacy.Body, withRegistry.Code, withRegistry.Body)
			}
			var payload map[string]any
			if err := json.Unmarshal(withRegistry.Body.Bytes(), &payload); err != nil {
				t.Fatalf("response is not JSON: %v", err)
			}
		})
	}
}

func TestSSEErrorFrameUsesRegistryPolicy(t *testing.T) {
	payload := `{"error":{"code":6004,"message":"将在 2026-12-01 18:33:27 UTC+8 重置"}}`
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		return http.StatusOK, "data: " + payload + "\n\n", true
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up, Adapters: testWorkBuddyRegistry(t), MaxRotate: 1})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[],"stream":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	st, _ := p.Status("u1")
	if len(st.RateLimitedModels) != 1 || st.RateLimitedModels[0].Model != "glm-5.2" {
		t.Fatalf("SSE error frame did not apply model-rate policy: %+v", st)
	}
}

type forcedClassifierAdapter struct {
	httpCalls  int
	frameCalls int
}

func (forcedClassifierAdapter) ID() string          { return workbuddyAdapterID }
func (forcedClassifierAdapter) DisplayName() string { return "Forced" }
func (forcedClassifierAdapter) Version() string     { return "test" }
func (forcedClassifierAdapter) OwnedBy() string     { return "forced" }
func (forcedClassifierAdapter) PublicModelID(route, model string) string {
	return route + ":" + model
}
func (forcedClassifierAdapter) ResolveModel(selector string) (port.ModelResolution, bool) {
	return port.ModelResolution{Platform: workbuddyAdapterID, Route: "cn", Model: selector}, true
}
func (a *forcedClassifierAdapter) ClassifyHTTP(status int, body []byte, retryAfter time.Duration) port.PlatformError {
	a.httpCalls++
	return port.PlatformError{Class: port.ErrorContentBlocked, Status: status, Message: string(body), RetryAfter: retryAfter}
}
func (a *forcedClassifierAdapter) ClassifyFrame(payload []byte) port.PlatformError {
	a.frameCalls++
	return port.PlatformError{Class: port.ErrorRateLimited, Message: string(payload), ModelScoped: true}
}
func (a *forcedClassifierAdapter) Hint(port.PlatformError, []byte, port.HintContext) string {
	return "forced-platform-hint"
}

func TestChatUsesInjectedErrorClassifierAndHinter(t *testing.T) {
	forced := &forcedClassifierAdapter{}
	reg, err := adapter.NewRegistry(workbuddyAdapterID)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(forced); err != nil {
		t.Fatal(err)
	}
	up := newFakeUpstream(t, func(string) (int, string, bool) { return http.StatusInternalServerError, `raw-upstream-body`, false })
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up, Adapters: reg, MaxRotate: 1, PromptMode: "custom"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"alias","messages":[]}`)))
	if rec.Code != http.StatusBadRequest || forced.httpCalls != 1 {
		t.Fatalf("code=%d classifier_calls=%d body=%s", rec.Code, forced.httpCalls, rec.Body)
	}
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Hint    string `json:"gateway_hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != "content_blocked" || payload.Error.Message != "raw-upstream-body" || payload.Error.Hint != "forced-platform-hint" {
		t.Fatalf("unexpected response: %s", rec.Body)
	}
	st, _ := p.Status("u1")
	if st.Disabled || st.Cooling || st.ErrTotal != 0 {
		t.Fatalf("content-blocked policy must not penalize account: %+v", st)
	}
	frame := h.classifyFrameError("alias", []byte(`{"error":{"message":"x"}}`))
	if forced.frameCalls != 1 || frame.Class != port.ErrorRateLimited || !frame.ModelScoped {
		t.Fatalf("frame classifier not used: calls=%d err=%+v", forced.frameCalls, frame)
	}
}
