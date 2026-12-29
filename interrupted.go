package task

import stderrors "errors"

// ErrInterrupted is returned when a run is cancelled by SIGINT, SIGTERM or
// SIGHUP. Both the TUI and plain paths return it so main can exit 130
// consistently instead of printing a generic cancellation error.
var ErrInterrupted = stderrors.New("interrupted")
