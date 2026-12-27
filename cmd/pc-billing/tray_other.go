//go:build !windows

package main

import (
	"pc-billing/internal/config"
	"pc-billing/internal/server"
	"pc-billing/internal/win"
)

func newOSController() win.OSController {
	return win.NewMockController()
}

func runTray(_ *config.Store, _ *server.Server, quit chan struct{}) {
	<-quit
}
