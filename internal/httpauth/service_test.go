package httpauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireServiceToken(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		name  string
		token string
		path  string
		got   string
		want  int
	}{
		{"disabled", "", "/v1/models", "", http.StatusNoContent},
		{"valid", "secret", "/v1/models", "secret", http.StatusNoContent},
		{"missing", "secret", "/v1/models", "", http.StatusUnauthorized},
		{"wrong", "secret", "/v1/models", "other", http.StatusUnauthorized},
		{"livez bypass", "secret", "/livez", "", http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.got != "" {
				req.Header.Set(ServiceTokenHeader, tc.got)
			}
			rec := httptest.NewRecorder()
			RequireServiceToken(tc.token, next).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("code=%d want %d body=%s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}
