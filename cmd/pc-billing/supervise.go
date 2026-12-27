package main

import (
	"log"
	"time"
)

// agentArg marks the process that does the real work; without it the program only guards that process.
const agentArg = "-agent"

// supervise runs the agent again whenever it ends abnormally. Exit code 0 means someone chose
// "Keluar" or an update took over, so the guard stops as well.
func supervise(run func() int, sleep func(time.Duration)) {
	for {
		started := time.Now()
		code := run()
		if code == 0 {
			return
		}
		wait := 2 * time.Second
		if time.Since(started) < 10*time.Second {
			wait = 10 * time.Second // it fails right at the start, so do not hurry
		}
		log.Printf("program berhenti tidak normal (kode %d), dinyalakan lagi dalam %s", code, wait)
		sleep(wait)
	}
}
