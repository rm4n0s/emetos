package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/rm4n0s/errors"
	"github.com/rm4n0s/glutter/gluttertest"
	"github.com/rm4n0s/glutter/widgets"

	"github.com/rm4n0s/emetos/extension"
	"github.com/rm4n0s/emetos/internal/core/document"
	"github.com/rm4n0s/emetos/internal/core/storage"
)

// The panics of the background goroutines of the window (SPEC §13: a panic in a background goroutine is recovered, logged, reported
// once, and the window stays open). The helper that every goroutine without a failure path of its own goes through is tested here,
// then four goroutines of different shapes: one with a failure path, a loop, a goroutine that releases something, and the backups
// that are written before the window hides.

// panicsInBackground is the function that panics, on the goroutine of the work.
func panicsInBackground() { panic("the work panicked") }

// panickingBody is background work that panics.
func panickingBody() error {
	panicsInBackground()
	return nil
}

// failingBody is background work that returns an error.
func failingBody() error { return errors.New("TestBackgroundFailed", "the work failed") }

// logsOf is a logger that keeps its JSON lines, for the errors that loggedErrors reads back.
func logsOf() (*syncBuffer, *slog.Logger) {
	logs := &syncBuffer{}
	return logs, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

func TestBackgroundWorkThatPanicsIsLoggedAndShownOnceAndTheWindowGoesOn(t *testing.T) {
	logs, logger := logsOf()
	r := newDebugRigWith(t, debugFolder(t, nil), rigOpts{logger: logger})
	s := r.ts.Element(gluttertest.ByType[*shell]()).(*widgets.StatefulElement).State().(*shellState)
	ran := make(chan struct{}, 1)
	tests := []struct {
		name, what string
		body       func() error
		start      func(what string, body func() error)
		// message is the message of the log line, "" when nothing is logged; tag the Tag of the logged error; route the route of it
		message, tag, route string
		// shown is the notification, "" when nothing is shown
		shown string
	}{
		{"a panic of the work of a window", "Doing the work", panickingBody, r.win.background().run,
			backgroundPanicked, errors.TagPanic,
			"TestBackgroundWorkThatPanicsIsLoggedAndShownOnceAndTheWindowGoesOn->backgroundWork.run->panickingBody->panicsInBackground.Panic",
			"Doing the work failed unexpectedly: the work panicked"},
		{"an error that the work returns", "Doing the work", failingBody, r.win.background().run,
			backgroundFailed, "TestBackgroundFailed",
			"TestBackgroundWorkThatPanicsIsLoggedAndShownOnceAndTheWindowGoesOn->backgroundWork.run->failingBody.TestBackgroundFailed",
			"Doing the work failed: the work failed"},
		// the process has no window to show it on (the tray, the signal, the grammars): the panic is only logged
		{"a panic of the work of the process", "Doing the work of the process", panickingBody, r.win.Process.background().run,
			backgroundPanicked, errors.TagPanic,
			"TestBackgroundWorkThatPanicsIsLoggedAndShownOnceAndTheWindowGoesOn->backgroundWork.run->panickingBody->panicsInBackground.Panic",
			""},
		{"work that ends well", "Doing the work", func() error { ran <- struct{}{}; return nil }, r.win.background().run, "", "", "", ""},
	}
	// no subtests: the window is driven from the goroutine that made it, which is its UI thread
	for _, tt := range tests {
		logs.mu.Lock()
		logs.buf.Reset()
		logs.mu.Unlock()
		before := notesMade(r.win.Notify.Items())
		tt.start(tt.what, tt.body)
		if tt.message == "" {
			r.waitFor("the work to end", func() bool { return len(ran) == 1 })
			<-ran
		} else {
			r.waitFor("the failure to be logged", func() bool { return len(loggedErrors(t, logs, tt.message)) > 0 })
		}
		if tt.shown != "" {
			r.waitFor("the user to be told", func() bool { return notesMade(r.win.Notify.Items()) > before })
		}
		r.pump()
		logged := loggedErrors(t, logs, tt.message)
		wantLogged := 1
		if tt.message == "" {
			wantLogged = 0
		}
		if len(logged) != wantLogged {
			t.Fatalf("%s: %d errors were logged with %q, want %d", tt.name, len(logged), tt.message, wantLogged)
		}
		told := notesMade(r.win.Notify.Items()) - before
		wantTold := uint64(0)
		if tt.shown != "" {
			wantTold = 1
		}
		if told != wantTold {
			t.Errorf("%s: the user was told %d times, want %d", tt.name, told, wantTold)
		}
		if tt.shown != "" {
			found := false
			for _, item := range r.win.Notify.Items() {
				found = found || item.Message == tt.shown
			}
			if !found {
				t.Errorf("%s: no notification says %q", tt.name, tt.shown)
			}
		}
		if wantLogged == 1 {
			if logged[0].Tag != tt.tag || !logged[0].HasRoute(tt.route) {
				t.Errorf("%s: the error is %q with the route %s, want %q with %s", tt.name, logged[0].Tag, logged[0].Route(), tt.tag, tt.route)
			}
		}
		if !s.Mounted() {
			t.Fatalf("%s: the window is gone", tt.name)
		}
	}
}

// panickingContext is a context that panics when it is asked whether it ended: the work that reads with it panics on its goroutine.
type panickingContext struct{ context.Context }

func (panickingContext) Err() error            { panic("the context panicked") }
func (panickingContext) Done() <-chan struct{} { panic("the context panicked") }

func TestAPanicWhileAnExtensionOpensAFileTakesThePathOfAFailedOpen(t *testing.T) {
	logs, logger := logsOf()
	r := newDebugRigWith(t, debugFolder(t, nil), rigOpts{logger: logger})
	path := filepath.Join(r.folder, "main.go")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	docs := extensionDocuments{w: r.win}
	// no subtests: the window is driven from the goroutine that made it, which is its UI thread
	open := func(ctx context.Context) error {
		result := make(chan error, 1)
		docs.OpenFile(ctx, path, extension.Position{}, func(_ *document.Document, err error) { result <- err })
		var got error
		r.waitFor("the open to end", func() bool {
			select {
			case got = <-result:
				return true
			default:
				return false
			}
		})
		return got
	}
	before := notesMade(r.win.Notify.Items())
	got := open(panickingContext{context.Background()})
	appErr, ok := errors.FromError(got)
	if !ok || appErr.Tag != errors.TagPanic {
		t.Fatalf("the open ended with %v, want an *errors.Error with the Tag %s", got, errors.TagPanic)
	}
	// the requester gets the panic as its error, and the route runs from the open down to the function that panicked
	if !appErr.HasRoute("TestAPanicWhileAnExtensionOpensAFileTakesThePathOfAFailedOpen.func1->extensionDocuments.OpenFile->extensionDocuments.OpenFile.func1->Documents.Acquire->") {
		t.Errorf("unexpected failure path: %s", appErr.Route())
	}
	r.waitFor("the user to be told", func() bool { return notesMade(r.win.Notify.Items()) > before })
	r.pump()
	logged := loggedErrors(t, logs, backgroundPanicked)
	if len(logged) != 1 || notesMade(r.win.Notify.Items())-before != 1 {
		t.Fatalf("%d panics were logged and the user was told %d times, want 1 and 1", len(logged), notesMade(r.win.Notify.Items())-before)
	}
	wantPanicRoute(t, "the open", logged[0], "extensionDocuments.OpenFile->extensionDocuments.OpenFile.func1->")
	// the window goes on: the same open works with a context that does not panic
	if err := open(context.Background()); err != nil {
		t.Errorf("the next open failed: %v", err)
	}
}

func TestAPanicInALoopAndInARefreshReleasesWhatTheyHoldAndTheWindowGoesOn(t *testing.T) {
	logs, logger := logsOf()
	r := newDebugRigWith(t, debugFolder(t, nil), rigOpts{logger: logger})
	s := r.ts.Element(gluttertest.ByType[*shell]()).(*widgets.StatefulElement).State().(*shellState)
	// the window has no test service here: the loop and the refresh each call a method of it and panic on the nil service
	if r.win.TestingService() != nil {
		saved := r.win.Testing
		r.win.Testing = nil
		t.Cleanup(func() { r.win.Testing = saved })
	}
	st := &s.testing

	// the loop that counts up the duration of a run: it panics, stays stopped, and lets go of the flag that keeps a second one away
	before := notesMade(r.win.Notify.Items())
	s.testingTick(widgets.WidgetsBindingOf(s.Context()))
	r.waitFor("the panic to be logged", func() bool { return len(loggedErrors(t, logs, backgroundPanicked)) > 0 })
	r.waitFor("the user to be told", func() bool { return notesMade(r.win.Notify.Items()) > before })
	r.waitFor("the flag to be let go", func() bool { return !st.ticking.Load() })
	logged := loggedErrors(t, logs, backgroundPanicked)
	if len(logged) != 1 || notesMade(r.win.Notify.Items())-before != 1 {
		t.Fatalf("%d panics were logged and the user was told %d times, want 1 and 1", len(logged), notesMade(r.win.Notify.Items())-before)
	}
	wantPanicRoute(t, "the loop", logged[0], "shellState.testingTick->backgroundWork.run->shellState.testingTick.func1->Service.IsRunning")
	if !logged[0].HasRoute("TestAPanicInALoopAndInARefreshReleasesWhatTheyHoldAndTheWindowGoesOn") {
		t.Errorf("the route %s does not start below the test", logged[0].Route())
	}

	// the refresh: the busy flag is let go and the context is cancelled, so that the next refresh can start
	before = notesMade(r.win.Notify.Items())
	s.refreshTests()
	r.waitFor("the second panic to be logged", func() bool { return len(loggedErrors(t, logs, backgroundPanicked)) > 1 })
	r.waitFor("the user to be told of it", func() bool { return notesMade(r.win.Notify.Items()) > before })
	r.waitFor("the flag to be let go", func() bool { return !st.refreshing.Load() })
	r.pump()
	logged = loggedErrors(t, logs, backgroundPanicked)
	if len(logged) != 2 || notesMade(r.win.Notify.Items())-before != 1 {
		t.Fatalf("%d panics were logged and the user was told %d times for the refresh, want 2 and 1", len(logged), notesMade(r.win.Notify.Items())-before)
	}
	wantPanicRoute(t, "the refresh", logged[1], "shellState.refreshTests->backgroundWork.run->shellState.refreshTests.func1->Service.RefreshTests")
	// the window goes on: another refresh starts, which it could not while the flag was held
	s.refreshTests()
	r.waitFor("the third panic to be logged", func() bool { return len(loggedErrors(t, logs, backgroundPanicked)) > 2 })
	if !s.Mounted() {
		t.Error("the window is gone")
	}
}

func TestAPanicInTheBackupsBeforeTheWindowHidesIsLoggedAndTheWindowHidesAnyway(t *testing.T) {
	logs, logger := logsOf()
	var armed atomic.Bool
	opts := ProcessOptions{Logger: logger, BackupWriteFile: func(path string, data []byte) error {
		if armed.Load() {
			return panickingBackupWrite(path, data)
		}
		return storage.WriteFileAtomic(path, data)
	}}
	r := runTrayWith(t, map[string]any{"files.hotExit": "onExit"}, opts, "one")
	w := r.workspaceOf(r.dirs[0])
	r.edit(w, filepath.Join(r.dirs[0], "a.go"))
	before := notesMade(r.m.p.Notify.Items())
	armed.Store(true)
	r.closeButton()
	// the window hides as it does after a backup that failed, the panic is logged with the route from backupForHide down to the
	// function that panicked, and nothing is shown: the window is going away
	r.waitFor("the window to hide", r.hidden)
	armed.Store(false)
	logged := loggedErrors(t, logs, "the unsaved documents cannot be backed up before the window is hidden")
	if len(logged) != 1 {
		t.Fatalf("%d failures were logged, want 1", len(logged))
	}
	wantPanicRoute(t, "the backups", logged[0],
		"Workspaces.backupForHide->Workspaces.backupForHide.func1->BackupBatch.Write->BackupStore.Write->")
	if !logged[0].HasRoute("panickingBackupWrite.Panic") {
		t.Errorf("unexpected failure path: %s", logged[0].Route())
	}
	if got := notesMade(r.m.p.Notify.Items()) - before; got != 0 {
		t.Errorf("the user was told %d times, want none", got)
	}
	// the window goes on: it shows again
	r.fd.ClickTrayMenuItem("Show Emetos")
	r.settle()
	r.waitFor("the window to show", func() bool { return !r.hidden() })
}

// panickingBackupWrite is the write of a backup that panics.
func panickingBackupWrite(string, []byte) error { panic("the write panicked") }
