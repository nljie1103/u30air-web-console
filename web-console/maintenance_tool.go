//go:build maintenance_tool

// Built using an explicit shared source list, not the web daemon. This tiny
// program is bundled with the Windows manager so offline legacy ZIPs can
// use the same device transaction protocol without a network dependency.
package main

import (
	"flag"
	"log"
)

var version = "maintenance"

func main() {
	state := flag.String("state-dir", "/data/local/tmp/android-web-desktop", "device state directory")
	submit := flag.String("submit-job", "", "submit a detached transaction")
	run := flag.String("run-job", "", "internal device transaction")
	wait := flag.String("wait-job", "", "wait for a submitted transaction")
	flag.Parse()
	handled, err := handleJobCommand(*state, *submit, *run, *wait)
	if err != nil {
		log.Fatal(err)
	}
	if !handled {
		log.Fatal("missing job action")
	}
}
