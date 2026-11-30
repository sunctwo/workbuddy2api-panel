package workbuddy

import (
	"net/http"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/port"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestClassifyHTTPMatchesLegacyKinds(t *testing.T) {
	a := New()
	cases := []struct {
		name      string
		status    int
		body      string
		wantKind  upstream.ErrKind
		wantClass port.ErrorClass
	}{
		{"none", http.StatusOK, ``, upstream.ErrNone, port.ErrorNone},
		{"hard credit", http.StatusPaymentRequired, ``, upstream.ErrHardCredit, port.ErrorQuotaExhausted},
		{"soft rate", http.StatusTooManyRequests, ``, upstream.ErrSoftRate, port.ErrorRateLimited},
		{"session dead", http.StatusUnauthorized, `{"code":12153,"msg":"Offline user session not found"}`, upstream.ErrSessionDead, port.ErrorSessionExpired},
		{"not found", http.StatusNotFound, `{"requestId":"11102","msg":"ok"}`, upstream.ErrNotFound, port.ErrorNotFound},
		{"server", http.StatusInternalServerError, `boom`, upstream.ErrServer, port.ErrorUpstreamServer},
		{"content blocked", http.StatusBadRequest, `unapproved channel`, upstream.ErrContentBlocked, port.ErrorContentBlocked},
		{"bad params", http.StatusBadRequest, `{"code":11101,"msg":"x"}`, upstream.ErrBadParams, port.ErrorBadParams},
		{"account restricted", http.StatusBadRequest, `{"code":11140,"msg":"request illegal"}`, upstream.ErrAccountFault, port.ErrorAccountFault},
		{"channel refused", http.StatusBadRequest, `{"code":"11-128","msg":"request illegal"}`, upstream.ErrChannelRefused, port.ErrorChannelRejected},
		{"model unavailable", http.StatusBadRequest, `{"code":11102,"msg":"service info not found"}`, upstream.ErrModelBlocked, port.ErrorModelUnavailable},
		{"waf", http.StatusForbidden, `<html>403 Forbidden</html>`, upstream.ErrWafBlock, port.ErrorWAFBlocked},
		{"prompt too long", http.StatusBadRequest, `{"code":11115,"msg":"prompt is too long"}`, upstream.ErrPromptTooLong, port.ErrorPromptTooLong},
		{"invalid image", http.StatusBadRequest, `{"code":11135,"msg":"invalid_image_data"}`, upstream.ErrImageInvalid, port.ErrorInvalidImage},
		{"capacity full", http.StatusTooManyRequests, `{"code":6021,"msg":"queue.full.title"}`, upstream.ErrUpstreamBusy, port.ErrorCapacityFull},
		{"client error", http.StatusBadRequest, `bad request`, upstream.ErrClient, port.ErrorClientError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := upstream.Classify(tc.status, tc.body); got != tc.wantKind {
				t.Fatalf("legacy Classify=%v want %v", got, tc.wantKind)
			}
			got := a.ClassifyHTTP(tc.status, []byte(tc.body), 45*time.Second)
			if got.Class != tc.wantClass || got.Status != tc.status || got.Message != tc.body || got.RetryAfter != 45*time.Second {
				t.Fatalf("ClassifyHTTP=%+v want class=%v status=%d body=%q retry=45s", got, tc.wantClass, tc.status, tc.body)
			}
			if got.Error() != tc.body {
				t.Errorf("Error()=%q want %q", got.Error(), tc.body)
			}
		})
	}
}

func TestClassifyHTTPMetadata(t *testing.T) {
	a := New()
	t.Run("model scoped reset", func(t *testing.T) {
		body := `{"code":6004,"msg":"将在 2026-12-01 18:33:27 UTC+8 重置"}`
		got := a.ClassifyHTTP(http.StatusTooManyRequests, []byte(body), 0)
		wantReset, ok := upstream.ParseRateReset(body)
		if !ok {
			t.Fatal("test body must contain a parseable reset")
		}
		if got.Class != port.ErrorRateLimited || !got.ModelScoped || !got.ResetAt.Equal(wantReset) {
			t.Fatalf("got=%+v want rate_limited model_scoped reset=%v", got, wantReset)
		}
	})
	t.Run("account restricted", func(t *testing.T) {
		got := a.ClassifyHTTP(http.StatusBadRequest, []byte(`{"code":11140,"msg":"request illegal"}`), 0)
		if got.Class != port.ErrorAccountFault || !got.AccountRestricted {
			t.Fatalf("got=%+v want restricted account fault", got)
		}
	})
	t.Run("registration incomplete is not restricted", func(t *testing.T) {
		got := a.ClassifyHTTP(http.StatusTooManyRequests, []byte(`{"code":14017,"msg":"trial not activated"}`), 0)
		if got.Class != port.ErrorAccountFault || got.AccountRestricted {
			t.Fatalf("got=%+v want non-restricted account fault", got)
		}
	})
	for body, wantReason := range map[string]string{
		`{"code":11102,"msg":"service info not found"}`:             upstream.ModelBlockReason,
		`{"code":11158,"msg":"model is not allowed for user type"}`: upstream.ModelForbiddenReason,
	} {
		got := a.ClassifyHTTP(http.StatusBadRequest, []byte(body), 0)
		if got.Class != port.ErrorModelUnavailable || got.ModelBlockReason != wantReason {
			t.Errorf("body=%s got=%+v want reason=%q", body, got, wantReason)
		}
	}
}

func TestClassifyFrameAndHintMatchLegacy(t *testing.T) {
	a := New()
	cases := []struct {
		name    string
		payload string
		want    upstream.ErrKind
	}{
		{"model rate", `{"error":{"code":6004,"message":"将在 2026-12-01 18:33:27 UTC+8 重置"}}`, upstream.ErrSoftRate},
		{"content", `{"error":{"message":"unapproved channel"}}`, upstream.ErrContentBlocked},
		{"unknown", `{"error":{"message":"bad request"}}`, upstream.ErrClient},
	}
	ctx := port.HintContext{Model: "glm-5.2", HasImage: true, ModelInCatalog: true, ModelSupportsImages: false}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := upstream.FrameKind(tc.payload); got != tc.want {
				t.Fatalf("legacy FrameKind=%v want %v", got, tc.want)
			}
			got := a.ClassifyFrame([]byte(tc.payload))
			if got.Class != classForKind(tc.want) || got.Message != tc.payload {
				t.Fatalf("ClassifyFrame=%+v want class=%v payload=%q", got, classForKind(tc.want), tc.payload)
			}
			wantHint := upstream.GatewayHint(tc.want, tc.payload, upstream.HintContext{
				Model:               ctx.Model,
				HasImage:            ctx.HasImage,
				ModelSupportsImages: ctx.ModelSupportsImages,
				ModelInCatalog:      ctx.ModelInCatalog,
			})
			if hint := a.Hint(got, []byte(tc.payload), ctx); hint != wantHint {
				t.Errorf("Hint=%q want %q", hint, wantHint)
			}
		})
	}
}
