package task

import (
	"os"

	"github.com/go-task/task/v3/internal/logger"
)

const maxInterruptSignals = 3

// InterruptWatcher mirrors plain-mode interrupt handling: the first two
// interrupts are reported but do not stop the run; the third forces shutdown.
// Both the TUI and plain paths share it so they cannot drift.
type InterruptWatcher struct {
	logger *logger.Logger
	count  int
}

func NewInterruptWatcher(l *logger.Logger) *InterruptWatcher {
	return &InterruptWatcher{logger: l}
}

// Notify records one interrupt and reports whether the third was reached.
func (w *InterruptWatcher) Notify(sig os.Signal) bool {
	w.count++
	if w.count >= maxInterruptSignals {
		w.logger.Errf(logger.Red, "task: Signal received for the third time: %q. Forcing shutdown\n", sig)
		return true
	}
	w.logger.Outf(logger.Yellow, "task: Signal received: %q\n", sig)
	return false
}
