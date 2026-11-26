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
