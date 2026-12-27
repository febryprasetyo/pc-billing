//go:build windows

// Command pc-billing-login types a Windows sign-in secret on the lock screen.
// For now it only holds the feasibility test.
package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/svc"
)

const testSecret = "0000-uji" // wrong on purpose

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "-state":
			st, err := consoleState()
			fmt.Println(st, err)
			return
		case typeArg:
			os.Exit(typeFromStdin())
		}
	}
	if inService, err := svc.IsWindowsService(); err != nil || !inService {
		fmt.Fprintln(os.Stderr, "program ini dijalankan sebagai layanan Windows")
		os.Exit(2)
	}
	if err := svc.Run("PCBillingLoginUji", testService{}); err != nil {
		os.Exit(1)
	}
}

func typeFromStdin() int {
	secret, err := io.ReadAll(io.LimitReader(os.Stdin, 1024))
	if err != nil {
		return 1
	}
	defer clear(secret)
	exe, _ := os.Executable()
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "pembantu.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	err = typeOnLogon(secret)
	log.Printf("selesai: err=%v", err)
	if errors.Is(err, errNotLogon) {
		return exitNotLogon
	} else if err != nil {
		return 1
	}
	return 0
}

type testService struct{}

// Execute waits for the lock screen, types the wrong PIN once and stops.
func (testService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	exe, _ := os.Executable()
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "uji.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	log.Print("menunggu PC dikunci (paling lama 3 menit)")
	deadline := time.After(3 * time.Minute)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case c := <-req:
			if c.Cmd == svc.Stop || c.Cmd == svc.Shutdown {
				return false, 0
			}
		case <-deadline:
			log.Print("GAGAL: PC tidak dikunci")
			return false, 0
		case <-tick.C:
			if st, err := consoleState(); err != nil || st != stateLocked {
				continue
			}
			log.Print("PC terkunci, mengetik dalam 5 detik")
			time.Sleep(5 * time.Second)
			if err := runTyper([]byte(testSecret)); err != nil {
				log.Printf("GAGAL: %v", err)
			} else {
				log.Print("ketikan terkirim")
			}
			return false, 0
		}
	}
}
