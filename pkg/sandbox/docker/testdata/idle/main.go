// Command idle stands in for a supervisor program in the backend's tests: started with the
// argument "idle" it waits until it is sent SIGTERM or SIGINT and then exits 0.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "idle" {
		fmt.Fprintln(os.Stderr, "usage: idle idle")
		os.Exit(2)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
}
