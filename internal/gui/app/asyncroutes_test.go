package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rm4n0s/errors"
	"github.com/rm4n0s/glutter/gluttertest"
	"github.com/rm4n0s/glutter/widgets"

	"github.com/rm4n0s/emetos/internal/core/document"
	"github.com/rm4n0s/emetos/internal/core/fileio"
	"github.com/rm4n0s/emetos/internal/core/notify"
	"github.com/rm4n0s/emetos/internal/core/workspace"
	"github.com/rm4n0s/emetos/internal/gui/testutil"
)

// The routes of errors that cross from a goroutine to the UI thread (errors.Async, CLAUDE.md "Error handling"): the log holds the
// route from the function that started the work, as if it had done the work itself.

// loggedErrors are the errors of the lines of a JSON log that have the message, replayed from what was logged.
func loggedErrors(t *testing.T, logs *syncBuffer, message string) []errors.ErrorJson {
	t.Helper()
	logs.mu.Lock()
	text := logs.buf.String()
	logs.mu.Unlock()
	var out []errors.ErrorJson
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry struct {
			Msg string           `json:"msg"`
			Err errors.ErrorJson `json:"err"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("the log line %q: %v", line, err)
		}
		if entry.Msg == message {
			out = append(out, entry.Err)
		}
	}
	return out
}

// failingRequest is a request of a service that fails on the goroutine it runs on.
func failingRequest(context.Context) error {
	return errors.New("TestRequestFailed", "the request failed")
}

func TestAFailedRequestIsLoggedWithTheRouteOfTheCommandThatAsked(t *testing.T) {
	logs := &syncBuffer{}
	r := newDebugRigWith(t, debugFolder(t, nil), rigOpts{logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))})
	s := r.ts.Element(gluttertest.ByType[*shell]()).(*widgets.StatefulElement).State().(*shellState)
	tests := []struct {
		name, message, route string
		start                func()
	}{
		{"a request of the debug service", "a debug request failed",
			"shellState.goDebug->shellState.goDebug.func1->failingRequest.TestRequestFailed",
			func() { s.goDebug("test", failingRequest) }},
		{"a request of the test service", "a testing request failed",
			"shellState.goTesting->shellState.goTesting.func1->failingRequest.TestRequestFailed",
			func() { s.goTesting("test", failingRequest) }},
	}
	// no subtests: the window is driven from the goroutine that made it, which is its UI thread
	for _, tt := range tests {
		tt.start()
		r.waitFor("the failure to be logged", func() bool { return len(loggedErrors(t, logs, tt.message)) > 0 })
		logged := loggedErrors(t, logs, tt.message)
		if len(logged) != 1 {
			t.Fatalf("%s: %d errors were logged with %q, want 1", tt.name, len(logged), tt.message)
		}
		if items := r.win.Notify.Items(); len(items) == 0 {
			t.Errorf("%s: the user was not told", tt.name)
		}
		// the request ran on a goroutine of its own; the route starts above it, at the function that handed it over
		if !logged[0].HasRoute(tt.route) || !logged[0].HasRoute("TestAFailedRequestIsLoggedWithTheRouteOfTheCommandThatAsked") {
			t.Errorf("%s: unexpected failure path: %s, want %s below the test", tt.name, logged[0].Route(), tt.route)
		}
	}
}

func TestBackupFailuresBeforeTheWindowHidesAreLoggedOneByOne(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	r := runTrayWith(t, map[string]any{"files.hotExit": "onExit"}, ProcessOptions{Logger: logger}, "one", "two")
	w1, w2 := r.workspaceOf(r.dirs[0]), r.workspaceOf(r.dirs[1])
	r.edit(w1, filepath.Join(r.dirs[0], "a.go"))
	r.edit(w2, filepath.Join(r.dirs[1], "a.go"))
	// a file where the folder of the backups of each tab would be: both writes fail
	for _, w := range []*Workspace{w1, w2} {
		dir := filepath.Join(r.env.paths.BackupsDir(), w.stateID)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.closeButton()
	r.waitFor("the window to hide", r.hidden)
	// the two failures came back from the goroutine as one joined error and are logged apart (errors.Join and errors.All), each
	// with the route from backupForHide, which started the goroutine
	logged := loggedErrors(t, logs, "the unsaved documents cannot be backed up before the window is hidden")
	if len(logged) != 2 {
		t.Fatalf("%d failures were logged, want one for each tab", len(logged))
	}
	const want = "Workspaces.backupForHide->Workspaces.backupForHide.func1->BackupBatch.Write->BackupStore.Write.BackupWriteFailed"
	for _, e := range logged {
		if !e.HasRoute(want) {
			t.Errorf("unexpected failure path: %s, want %s", e.Route(), want)
		}
	}
}

// failingFileOp is a file operation that fails on the goroutine it runs on.
func failingFileOp(context.Context) (workspace.OpResult, error) {
	return workspace.OpResult{}, errors.New("TestFileOpFailed", "the operation failed")
}

func TestAFailedSaveAndAFailedFileOperationKeepTheRouteOfTheirStart(t *testing.T) {
	logs := &syncBuffer{}
	paths := testutil.Isolate(t)
	testutil.Settings(t, paths, map[string]any{"editor.fontSize": 14, "files.hotExit": "off", "window.menuBarVisibility": "classic"})
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	win, err := NewWorkspace(context.Background(), newTestProcess(ProcessOptions{Paths: paths, Logger: logger}), "")
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	a := newSaveAppWith(t, win, []string{"sub/a.txt"}, map[string]string{"sub/a.txt": "one\n"}, "sub/a.txt")

	// no subtests: the window is driven from the goroutine that made it, which is its UI thread

	// a save whose write fails: the folder of the file is gone, so the write, which runs on a goroutine, fails
	dir := filepath.Dir(a.files["sub/a.txt"])
	a.typeText("x")
	if err := os.Rename(dir, dir+".gone"); err != nil {
		t.Fatal(err)
	}
	a.press("ctrl+s")
	a.waitFor("the notification", func() bool { return len(a.notes()) == 1 })
	logged := loggedErrors(t, logs, "saving failed")
	if len(logged) != 1 {
		t.Fatalf("%d failed saves were logged, want 1", len(logged))
	}
	// from the key that ran the command, through the save, down to the write that failed on the goroutine
	const want = "shellState.saveDocument->shellState.writeJob->shellState.writeJob.func1->SaveJob.Write->Write->writeAtomic.FileNotFound"
	if !logged[0].HasRoute(want) || !logged[0].HasRoute("Workspace.DispatchKey->Registry.Run->") {
		t.Errorf("unexpected failure path: %s, want %s below the command", logged[0].Route(), want)
	}

	// a file operation that fails on its goroutine
	s := a.shell()
	var got error
	s.runFileOp(widgets.WidgetsBindingOf(s.Context()), failingFileOp, func(r opsRun) { got = r.err })
	a.waitFor("the operation to end", func() bool { return got != nil })
	appRoute(t, got, "shellState.runFileOp->shellState.runFileOp.func1->failingFileOp.TestFileOpFailed")
}

// The panics of the work that the window hands to a goroutine (SPEC §13: a panic in a background goroutine is recovered, logged,
// reported once, and the window stays open), through errors.AsyncRecover: the panic comes back as an error with the Tag
// errors.TagPanic and a route that ends at the function that panicked, and takes the path of any other failure of the work.

// panickingRequest is a request of a service that panics on the goroutine it runs on.
func panickingRequest(context.Context) error { panic("the request panicked") }

// panickingFileOp is a file operation that panics on the goroutine it runs on.
func panickingFileOp(context.Context) (workspace.OpResult, error) {
	panic("the operation panicked")
}

// wantPanicRoute checks that a logged error is the panic of the work, with the route from the function that handed the work over
// down to the function that panicked, and the whole route (no frame of the goroutine's own start).
func wantPanicRoute(t *testing.T, what string, e errors.ErrorJson, route string) {
	t.Helper()
	if e.Tag != errors.TagPanic {
		t.Errorf("%s: the Tag is %q, want %q", what, e.Tag, errors.TagPanic)
	}
	if !e.HasRoute(route) {
		t.Errorf("%s: unexpected failure path: %s, want %s", what, e.Route(), route)
	}
	if !strings.HasSuffix(e.Route(), "."+errors.TagPanic) {
		t.Errorf("%s: the route %s does not end at the Tag %s", what, e.Route(), errors.TagPanic)
	}
}

// notesMade is how many notifications the window has made so far: the last ID, which a new notification takes (a notification with a
// message that is shown already replaces the old one, so the number of items does not tell).
func notesMade(items []notify.Item) uint64 {
	var last uint64
	for _, n := range items {
		last = max(last, n.ID)
	}
	return last
}

func TestAPanicInARequestOfTheDebugOrTestServiceIsLoggedAndShownOnceAndTheWindowGoesOn(t *testing.T) {
	logs := &syncBuffer{}
	r := newDebugRigWith(t, debugFolder(t, nil), rigOpts{logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))})
	s := r.ts.Element(gluttertest.ByType[*shell]()).(*widgets.StatefulElement).State().(*shellState)
	tests := []struct {
		name, message, route string
		start                func(f func(context.Context) error)
	}{
		{"a request of the debug service", "a debug request failed",
			"shellState.goDebug->shellState.goDebug.func1->panickingRequest.Panic",
			func(f func(context.Context) error) { s.goDebug("test", f) }},
		{"a request of the test service", "a testing request failed",
			"shellState.goTesting->shellState.goTesting.func1->panickingRequest.Panic",
			func(f func(context.Context) error) { s.goTesting("test", f) }},
	}
	// no subtests: the window is driven from the goroutine that made it, which is its UI thread
	for _, tt := range tests {
		before := notesMade(r.win.Notify.Items())
		tt.start(panickingRequest)
		r.waitFor("the panic to be logged", func() bool { return len(loggedErrors(t, logs, tt.message)) > 0 })
		r.waitFor("the user to be told", func() bool { return notesMade(r.win.Notify.Items()) > before })
		// the window goes on: the next request, which fails, goes the same way, and the panic was told once, not again with it
		tt.start(failingRequest)
		r.waitFor("the next failure to be logged", func() bool { return len(loggedErrors(t, logs, tt.message)) > 1 })
		r.waitFor("the user to be told of it", func() bool { return notesMade(r.win.Notify.Items()) > before+1 })
		r.pump()
		logged := loggedErrors(t, logs, tt.message)
		if len(logged) != 2 {
			t.Fatalf("%s: %d errors were logged with %q, want the panic and the next failure", tt.name, len(logged), tt.message)
		}
		if got := notesMade(r.win.Notify.Items()) - before; got != 2 {
			t.Errorf("%s: the user was told %d times, want once for the panic and once for the next failure", tt.name, got)
		}
		wantPanicRoute(t, tt.name, logged[0], tt.route)
		if !logged[0].HasRoute("TestAPanicInARequestOfTheDebugOrTestServiceIsLoggedAndShownOnceAndTheWindowGoesOn") {
			t.Errorf("%s: the route %s does not start below the test", tt.name, logged[0].Route())
		}
		if logged[1].Tag != "TestRequestFailed" || !s.Mounted() {
			t.Errorf("%s: the window does not go on: the next failure is %q, mounted %v", tt.name, logged[1].Tag, s.Mounted())
		}
		logs.mu.Lock()
		logs.buf.Reset() // the next helper counts its own lines
		logs.mu.Unlock()
	}
}

func TestAPanicInASaveAndInAFileOperationIsLoggedAndShownOnceAndTheWindowGoesOn(t *testing.T) {
	logs := &syncBuffer{}
	paths := testutil.Isolate(t)
	testutil.Settings(t, paths, map[string]any{"editor.fontSize": 14, "files.hotExit": "off", "window.menuBarVisibility": "classic"})
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	win, err := NewWorkspace(context.Background(), newTestProcess(ProcessOptions{Paths: paths, Logger: logger}), "")
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	a := newSaveAppWith(t, win, []string{"a.txt"}, map[string]string{"a.txt": "one\n"}, "a.txt")
	s := a.shell()
	// no subtests: the window is driven from the goroutine that made it, which is its UI thread

	// a save whose write panics: the document is not left as one that is being written, the log holds the route from the key that
	// ran the command down to the function that panicked, and the user is told once
	s.saves.write = func(context.Context, *document.SaveJob) (fileio.FileStat, error) { panic("the write panicked") }
	a.typeText("x")
	a.press("ctrl+s")
	a.waitFor("the notification", func() bool { return len(a.notes()) == 1 })
	a.pump()
	logged := loggedErrors(t, logs, "saving failed")
	if len(logged) != 1 || len(a.notes()) != 1 {
		t.Fatalf("%d failed saves were logged and %d notifications shown, want 1 and 1", len(logged), len(a.notes()))
	}
	wantPanicRoute(t, "the save", logged[0],
		"Workspace.DispatchKey->Registry.Run->shellState.initSave.func1.func1->shellState.saveDocument->shellState.writeJob->shellState.writeJob.func1->TestAPanicInASaveAndInAFileOperationIsLoggedAndShownOnceAndTheWindowGoesOn.func1.Panic")
	doc := a.shell().activeEditor().doc
	if doc.SaveInFlight() || !doc.Dirty() {
		t.Errorf("after the panic the document is in flight %v and dirty %v, want not in flight and still dirty", doc.SaveInFlight(), doc.Dirty())
	}
	// the window goes on: the same save works once the write does
	s.saves.write = nil
	a.press("ctrl+s")
	a.waitFor("the save to finish", func() bool { return !a.dirtyTab("a.txt") })
	if got := a.fileText("a.txt"); !strings.Contains(got, "x") {
		t.Errorf("the file holds %q, want the text that was typed", got)
	}

	// a file operation that panics: the command's report is the one of a failed operation
	var got error
	var ran bool
	noteCount := func(message string) (n int) {
		for _, item := range a.notes() {
			if item.Message == message {
				n++
			}
		}
		return n
	}
	s.runFileOp(widgets.WidgetsBindingOf(s.Context()), panickingFileOp, func(r opsRun) {
		got = r.err
		s.reportOpError(r.err, nil)
	})
	a.waitFor("the operation to end", func() bool { return got != nil })
	a.waitFor("the user to be told", func() bool { return noteCount("the operation panicked") > 0 })
	a.pump()
	logged = loggedErrors(t, logs, "file operation failed")
	if len(logged) != 1 || noteCount("the operation panicked") != 1 {
		t.Fatalf("%d failed operations were logged and %d notifications shown, want 1 and 1", len(logged), noteCount("the operation panicked"))
	}
	appErr, ok := errors.FromError(got)
	if !ok || appErr.Tag != errors.TagPanic {
		t.Fatalf("the error of the operation is %v, want an *errors.Error with the Tag %s", got, errors.TagPanic)
	}
	wantPanicRoute(t, "the file operation", logged[0],
		"shellState.runFileOp->shellState.runFileOp.func1->panickingFileOp.Panic")
	if !logged[0].HasRoute("TestAPanicInASaveAndInAFileOperationIsLoggedAndShownOnceAndTheWindowGoesOn") {
		t.Errorf("the route %s does not start below the test", logged[0].Route())
	}
	// and the next operation runs
	s.runFileOp(widgets.WidgetsBindingOf(s.Context()), func(context.Context) (workspace.OpResult, error) { return workspace.OpResult{}, nil },
		func(r opsRun) { ran = r.err == nil })
	a.waitFor("the next operation to end", func() bool { return ran })
	if !s.Mounted() {
		t.Error("the shell is not mounted any more")
	}
}

// failingOpenURI is an OpenURI that fails.
func failingOpenURI(context.Context, widgets.BuildContext, string) error {
	return errors.New("TestOpenURIFailed", "the file manager failed")
}

// failingProfileWork is the work of a profile command that fails.
func failingProfileWork(context.Context) (string, error) {
	return "", errors.New("TestProfileTaskFailed", "the task failed")
}

// The routes of State work that returns an error (State.GoErr, CLAUDE.md "Error handling"): the error that the work makes has the
// route from the function that started it, through the two frames of GoErr, to the Tag, and `done` gets it on the UI thread.
func TestAFailureOfStateWorkKeepsTheRouteOfTheFunctionThatStartedIt(t *testing.T) {
	logs := &syncBuffer{}
	paths := testutil.Isolate(t)
	testutil.Settings(t, paths, map[string]any{"editor.fontSize": 14, "files.hotExit": "off", "window.menuBarVisibility": "classic"})
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	win, err := NewWorkspace(context.Background(), newTestProcess(ProcessOptions{Paths: paths, Logger: logger}), "")
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	a := newSaveAppWith(t, win, []string{"a.txt"}, map[string]string{"a.txt": "one\n"}, "a.txt")
	s := a.shell()
	const goErr = "->StateOf[...].GoErr->StateOf[...].GoErr.func1->"

	// no subtests: the window is driven from the goroutine that made it, which is its UI thread

	// the revert of a file that is gone: a call site of GoErr whose work makes the error (the read of the file)
	a.typeText("x")
	if err := os.Remove(a.files["a.txt"]); err != nil {
		t.Fatal(err)
	}
	a.run("workbench.action.files.revert")
	a.waitFor("the failure to be logged", func() bool { return len(loggedErrors(t, logs, "reverting failed")) > 0 })
	logged := loggedErrors(t, logs, "reverting failed")
	if len(logged) != 1 {
		t.Fatalf("%d failed reverts were logged, want 1", len(logged))
	}
	if want := "shellState.revertDocument" + goErr + "shellState.revertDocument.func2->RevertJob.Read->Read->readFile->checkRegular.FileNotFound"; !logged[0].HasRoute(want) {
		t.Errorf("the revert: unexpected failure path: %s, want %s", logged[0].Route(), want)
	}

	// the file manager that cannot show a folder: a call site whose work returns the error of a function it was given
	a.win.OpenURI = failingOpenURI
	s.revealInOS(widgets.WidgetsBindingOf(s.Context()), a.files["a.txt"])
	a.waitFor("the failure to be logged", func() bool { return len(loggedErrors(t, logs, "cannot show the folder in the file manager")) > 0 })
	logged = loggedErrors(t, logs, "cannot show the folder in the file manager")
	if want := "shellState.revealInOS" + goErr + "shellState.revealInOS.func1->failingOpenURI.TestOpenURIFailed"; len(logged) != 1 || !logged[0].HasRoute(want) {
		t.Errorf("the file manager: %d errors logged, route %v, want one with %s", len(logged), logged, want)
	}

	// the helper of the profile commands, which many call sites use: done gets the error, with the route, on the UI thread
	var got error
	s.profileTask(failingProfileWork, func(_ string, err error) { got = err })
	a.waitFor("the task to end", func() bool { return got != nil })
	appRoute(t, got, "shellState.profileTask"+goErr+"shellState.profileTask.func1->failingProfileWork.TestProfileTaskFailed")
}
