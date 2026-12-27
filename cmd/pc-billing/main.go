package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"syscall"
	"time"

	"pc-billing/internal/auth"
	"pc-billing/internal/config"
	"pc-billing/internal/server"
)

func main() {
	cfgPath, err := config.DefaultConfigPath()
	if err != nil {
		log.Fatalf("config path: %v", err)
	}
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o700)
	logPath := filepath.Join(filepath.Dir(cfgPath), "pc-billing.log")
	if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		defer lf.Close()
		// File lebih dulu: stderr tidak ada di build windowsgui dan kegagalannya menghentikan MultiWriter.
		log.SetOutput(io.MultiWriter(lf, os.Stderr))
		// Fatal runtime errors skip recover, so have Go write them to the log itself.
		_ = debug.SetCrashOutput(lf, debug.CrashOptions{})
	}
	if exe, err := os.Executable(); err == nil && runtime.GOOS == "windows" && !slices.Contains(os.Args[1:], agentArg) {
		runGuard(exe, cfgPath)
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC: %v\n%s", r, debug.Stack())
		}
	}()

	store, err := config.NewStore(cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	authMgr := auth.NewManager(store)
	osCtrl := newOSController()
	srv := server.New(store, authMgr, osCtrl)

	stopSync := make(chan struct{})
	srv.StartBackgroundSync(stopSync)

	addr := fmt.Sprintf(":%d", store.Port())
	httpSrv := &http.Server{
		Addr:    addr,
		Handler: srv.Handler(),
	}

	go func() {
		log.Printf("pc-billing listening on http://%s:%d", server.LocalLANIP(), store.Port())
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server: %v", err)
		}
	}()

	quit := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		close(quit)
	}()

	runTray(store, srv, quit)

	close(stopSync)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
