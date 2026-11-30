package httpauth

import (
	"crypto/subtle"
	"net/http"
)

// ServiceTokenHeader 是网关调用平台适配器时携带的服务令牌头。
const ServiceTokenHeader = "X-WB2A-Service-Token"

// RequireServiceToken 保护适配器服务的全部入口，只放行无需鉴权的 /livez。
// token 为空时保持旧部署行为（不启用服务间鉴权）。
func RequireServiceToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/livez" {
			next.ServeHTTP(w, r)
			return
		}
		got := r.Header.Get(ServiceTokenHeader)
		if subtle.ConstantTimeCompare(digest(got), digest(token)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"missing or invalid service token","type":"api_error","code":"invalid_service_token"}}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
