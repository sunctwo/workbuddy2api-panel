// gateway 是平台无关微服务网关入口。
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/gateway"
)

func main() {
	cfgPath := flag.String("config", "gateway.json", "网关配置路径（不存在时使用本地默认值）")
	flag.Parse()

	cfg, err := gateway.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load gateway config: %v", err)
	}
	g, err := gateway.New(cfg)
	if err != nil {
		log.Fatalf("init gateway: %v", err)
	}
	defer g.Close()

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           g.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       300 * time.Second,
		IdleTimeout:       120 * time.Second,
		// SSE 不能设置 WriteTimeout；流式生命周期由适配器与上下文取消负责。
	}
	go func() {
		log.Printf("gateway listening on %s adapters=%d", cfg.Listen, len(cfg.Adapters))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("gateway listen: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("gateway shutdown: %v", err)
	}
}
