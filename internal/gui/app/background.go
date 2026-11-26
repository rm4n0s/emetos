package app

import (
	"log/slog"

	"github.com/rm4n0s/errors"
)

// Background work of the window that has no failure path of its own (SPEC §13: a panic in a background goroutine is recovered, logged,
// reported once, and the window stays open). A goroutine that returns nothing, or that is a reader, a watcher or a waiter, is started
// through backgroundWork.run: its body runs through errors.AsyncRecover, so that a panic becomes an *errors.Error with the Tag
// errors.TagPanic and a route that ends at the function that panicked, is logged once with that route, and tells the user once. A loop
// that panicked stays stopped. Work that already hands an error to a place that logs and shows it uses errors.AsyncRecover there
// instead, so that the panic takes that path.

// backgroundWork is where the failure of work that runs on a goroutine is reported.
type backgroundWork struct {
	// log is the log that gets the failure with its route.
	log *slog.Logger
	// tell shows the message as one error notification, on the UI thread; nil where nothing can show it (the process and the tray: the
	// window may be hidden or gone), and the failure is only logged.
	tell func(message string)
}

// Messages of the log lines of backgroundWork.
const (
	// backgroundPanicked is the line of a panic of background work.
	backgroundPanicked = "background work failed unexpectedly"
	// backgroundFailed is the line of an error that the body of background work returned.
	backgroundFailed = "background work failed"
)

// run starts body on a goroutine. what says what the goroutine does as a phrase that a sentence can start with ("Reading the launch
// configuration"): the notification is "<what> failed unexpectedly: <the panic value>". The body is handed over through
// errors.AsyncRecover here, on the side that starts the goroutine, so that the route of the failure starts at the function that called
// run. An error that body returns is reported the same way, without "unexpectedly"; a body that handles its own errors returns nil. What
// a goroutine must release when it ends (a lock, a busy flag, a channel, a call of the UI thread) is released by a defer of the body,
// which also runs when the body panics.
func (b backgroundWork) run(what string, body func() error) {
	work := errors.AsyncRecover(body)
	go func() {
		if err := work(); err != nil {
			b.failed(what, err)
		}
	}()
}

// failed reports the failure of work that a goroutine did: one log line with the error (its Tag and route), and one notification.
func (b backgroundWork) failed(what string, err error) {
	if appErr, ok := errors.FromError(err); ok && appErr.Tag == errors.TagPanic {
		b.log.Error(backgroundPanicked, "work", what, "err", err)
		b.show(what + " failed unexpectedly: " + describe(err))
		return
	}
	b.log.Warn(backgroundFailed, "work", what, "err", err)
	b.show(what + " failed: " + describe(err))
}

// show tells the user, when something can.
func (b backgroundWork) show(message string) {
	if b.tell != nil {
		b.tell(message)
	}
}

// background is where the background work of the window reports a failure: the process log, and one notification on the window, unless
// the window is gone.
func (w *Workspace) background() backgroundWork {
	return backgroundWork{log: w.Process.Logger, tell: func(message string) {
		if w.ctx != nil && w.ctx.Err() != nil {
			return
		}
		w.onUI(func() { w.Notify.Error("Emetos", message) })
	}}
}

// background is where the background work of the process reports a failure: the process log only, because the window may be hidden or
// gone.
func (p *Process) background() backgroundWork {
	return backgroundWork{log: p.Logger}
}
