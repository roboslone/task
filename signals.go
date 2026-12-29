package task

import (
	"os"
	"os/signal"
	"syscall"
)

// NOTE(@andreynering): This function intercepts SIGINT and SIGTERM signals
// so the Task process is not killed immediately and processes running have
// time to do cleanup work. It deliberately does not cancel the run: the first
// interrupts are reported and the task keeps running, matching upstream plain
// mode. The third signal forces shutdown.
func (e *Executor) InterceptInterruptSignals() {
	w := NewInterruptWatcher(e.Logger)
	ch := make(chan os.Signal, maxInterruptSignals)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	go func() {
		for sig := range ch {
			if w.Notify(sig) {
				os.Exit(1)
			}
		}
	}()
}
