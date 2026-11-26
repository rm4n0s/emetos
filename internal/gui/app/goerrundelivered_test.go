package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rm4n0s/errors"
	"github.com/rm4n0s/glutter/foundation"
	"github.com/rm4n0s/glutter/widgets"

	"github.com/rm4n0s/emetos/internal/gui/testutil"
)

// State.GoErr (Glutter v1.17.15) reports an error that it cannot hand to done, because the screen was closed while the work ran, to the
// error reporter of the application as an error with the Tag widgets.TagGoErrUndelivered. It is no crash: the reporter logs it, with
// the Tag and the route of the error of the work, and the window goes on. Work that ends with the cancellation of the screen's context
// is not reported.

// openURIAfter is an OpenURI that waits for release and then fails with a real error, started and ended through the channels.
func openURIAfter(started chan<- struct{}, release <-chan struct{}) func(context.Context, widgets.BuildContext, string) error {
	return func(context.Context, widgets.BuildContext, string) error {
		started <- struct{}{}
		<-release
		return errors.New("TestOpenURIFailed", "the file manager failed")
	}
}

// openURIUntilCancelled is an OpenURI that waits for the end of its context and gives up with an error that has the cancellation as
// its cause, the way the functions of Emetos do (errors.NewErr with ctx.Err()); ended is closed when it returns.
func openURIUntilCancelled(started chan<- struct{}, ended chan<- struct{}) func(context.Context, widgets.BuildContext, string) error {
	return func(ctx context.Context, _ widgets.BuildContext, _ string) error {
		defer close(ended)
		started <- struct{}{}
		<-ctx.Done()
		return errors.NewErr("TestOpenURICancelled", ctx.Err())
	}
}

// reportedGoErr is what the logger of the reporter holds of the reports with the Tag GoErrUndelivered.
func reportedGoErr(t *testing.T, logs *syncBuffer) (entries []errors.ErrorJson) {
	t.Helper()
	logs.mu.Lock()
	text := logs.buf.String()
	logs.mu.Unlock()
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry struct {
			Level string           `json:"level"`
			Err   errors.ErrorJson `json:"err"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("the log line %q: %v", line, err)
		}
		if entry.Err.Tag == widgets.TagGoErrUndelivered {
			entries = append(entries, entry.Err)
		}
	}
	return entries
}

func TestTheErrorOfWorkOfAClosedScreenIsLoggedByTheReporterAndIsNoCrash(t *testing.T) {
	logs, logger := logsOf()
	paths := testutil.Isolate(t)
	testutil.Settings(t, paths, map[string]any{"editor.fontSize": 14, "files.hotExit": "off", "window.menuBarVisibility": "classic"})
	win, err := NewWorkspace(context.Background(), newTestProcess(ProcessOptions{Paths: paths, Logger: logger}), "")
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	a := newSaveAppWith(t, win, []string{"a.txt"}, map[string]string{"a.txt": "one\n"}, "a.txt")
	s := a.shell()
	// the reporter of the application, over the default one that logs
	m := &Workspaces{p: win.Process}
	report := m.errorReporter(widgets.DefaultErrorReporter(logger))
	started, release := make(chan struct{}, 1), make(chan struct{})
	win.OpenURI = openURIAfter(started, release)

	// the file manager is asked for a folder, and the screen is closed while the work runs
	s.revealFolder("/tmp")
	<-started
	a.ts.PumpWidget(widgets.NewSizedBoxShrink(nil))
	if s.Mounted() {
		t.Fatal("the shell is still mounted")
	}
	close(release)
	a.waitFor("the report", func() bool { return len(a.ts.Errors()) > 0 })
	// Glutter reported it once: the error of the work could not reach done, and it is not a panic
	errs := a.ts.TakeErrors()
	if len(errs) != 1 {
		t.Fatalf("%d errors were reported, want 1: %v", len(errs), errs)
	}
	appErr, ok := errors.FromError(errs[0])
	if !ok || appErr.Tag != widgets.TagGoErrUndelivered {
		t.Fatalf("the report is %v, want an *errors.Error with the Tag %s", errs[0], widgets.TagGoErrUndelivered)
	}
	if foundation.IsRecoveredPanic(errs[0]) || appErr.Tag == errors.TagPanic {
		t.Error("the report is taken for a panic")
	}
	// the error of the work keeps its own Tag and its whole route, from the function that started it
	all := errors.All(errs[0])
	if len(all) < 2 || all[1].Tag != "TestOpenURIFailed" ||
		!all[1].HasRoute("shellState.revealFolder->StateOf[...].GoErr->StateOf[...].GoErr.func1->shellState.revealFolder.func1->openURIAfter.func1.TestOpenURIFailed") {
		t.Fatalf("the original error of the report is %v", all)
	}

	// the reporter of the application logs it, once, with the Tag and the route of the original, and does nothing else with it
	report(errs[0])
	logged := reportedGoErr(t, logs)
	if len(logged) != 1 {
		t.Fatalf("%d reports were logged, want 1", len(logged))
	}
	if logged[0].Metadata["originalTag"] != "TestOpenURIFailed" ||
		!strings.Contains(logged[0].Metadata["originalRoute"].(string), "shellState.revealFolder->StateOf[...].GoErr") {
		t.Errorf("the log has the original tag %v and route %v", logged[0].Metadata["originalTag"], logged[0].Metadata["originalRoute"])
	}
	if m.tray.failed.Load() {
		t.Error("the report was taken for a failure of the tray")
	}
	if items := win.Notify.Items(); len(items) != 0 {
		t.Errorf("the user was told: %v", items) // the screen is gone, and a report is a log entry, not the "failed unexpectedly" notification
	}
}

func TestWorkOfAClosedScreenThatEndsWithTheCancellationIsNotReported(t *testing.T) {
	logs, logger := logsOf()
	paths := testutil.Isolate(t)
	testutil.Settings(t, paths, map[string]any{"editor.fontSize": 14, "files.hotExit": "off", "window.menuBarVisibility": "classic"})
	win, err := NewWorkspace(context.Background(), newTestProcess(ProcessOptions{Paths: paths, Logger: logger}), "")
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	a := newSaveAppWith(t, win, []string{"a.txt"}, map[string]string{"a.txt": "one\n"}, "a.txt")
	s := a.shell()
	started, ended := make(chan struct{}, 1), make(chan struct{})
	win.OpenURI = openURIUntilCancelled(started, ended)

	s.revealFolder("/tmp")
	<-started
	a.ts.PumpWidget(widgets.NewSizedBoxShrink(nil)) // the screen goes, and with it the context of the work
	<-ended
	for range 20 {
		a.ts.FlushPosted()
		a.pump()
	}
	if errs := a.ts.TakeErrors(); len(errs) != 0 {
		t.Errorf("the cancellation was reported: %v", errs)
	}
	if got := reportedGoErr(t, logs); len(got) != 0 {
		t.Errorf("the cancellation was logged as a report: %v", got)
	}
}
