package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rm4n0s/emetos/internal/core/settings"
	"github.com/rm4n0s/emetos/internal/core/snippet"
	"github.com/rm4n0s/emetos/internal/core/workspace"
)

// watchState is what a window keeps of its watcher (SPEC §10.5).
type watchState struct {
	mu sync.Mutex
	// watcher is nil until StartWatching.
	watcher *workspace.Watcher
	// made is closed when StartWatching makes the watcher; it is made by the first who waits (waitWatcher) or by StartWatching.
	made chan struct{}
	// ctx is the context of the watcher.
	ctx context.Context
	// folder are the stops of the targets of the folder, restarted when the watcher settings change.
	folder []func()
	// files are the stops of the files that are watched one by one, by path; a nil stop is a file
	// whose target is being added.
	files map[string]func()
	// userSettings and workspaceSettings are the settings files, userDir the folder of the user's
	// configuration.
	userSettings, workspaceSettings, userDir string
	// userKeybindings is the keybindings.json of the user.
	userKeybindings string
	// userStop stops the watch of userDir; nil while it is not watched.
	userStop func()
}

// SnippetWorkspace is what snippets know of the folder of the window: WORKSPACE_NAME and
// WORKSPACE_FOLDER (SPEC §9.9). A window with no folder has neither.
func (w *Workspace) SnippetWorkspace() snippet.WorkspaceResolver {
	if w.Workspace == nil {
		return snippet.WorkspaceResolver{}
	}
	return snippet.WorkspaceResolver{Name: w.Workspace.Name(), Folder: w.Workspace.Path()}
}

// openWorkspace opens the folder of the window and makes the tree follow the settings.
func (w *Workspace) openWorkspace(ctx context.Context, folder string) error {
	cfg := workspace.ConfigFromSettings(w.Settings)
	ws, err := workspace.Open(ctx, folder, workspace.Options{Config: &cfg})
	if err != nil {
		return err
	}
	w.folderMu.Lock()
	w.Workspace, w.Folder = ws, ws.Path()
	w.files = w.newFileIndex(ws.Path())
	w.folderMu.Unlock()
	return nil
}

// newFileIndex makes the list of the files of a folder for the quick open, with the settings of the file
// search. The shell walks it (it is not started here), so a window that never shows has no walk to stop.
func (w *Workspace) newFileIndex(folder string) *workspace.FileIndex {
	cfg := workspace.IndexConfigFromSettings(w.Settings)
	idx := workspace.NewFileIndex(folder, workspace.IndexOptions{Config: &cfg})
	w.watchExtensionFiles(idx)
	return idx
}

// FileIndex is the list of the files of the folder of the window that the quick open searches, or nil
// when no folder is open. It is walked in the background once the shell is shown, kept up to date with
// the events of the watcher and made again when the settings of the file search change. It is safe for
// concurrent use.
func (w *Workspace) FileIndex() *workspace.FileIndex {
	w.folderMu.RLock()
	defer w.folderMu.RUnlock()
	return w.files
}

// currentWorkspace is the workspace of the window, for the goroutines that do not run on the UI thread.
func (w *Workspace) currentWorkspace() *workspace.Workspace {
	w.folderMu.RLock()
	defer w.folderMu.RUnlock()
	return w.Workspace
}

// syncWorkbenchState sets the context key workbenchState: "folder" with a folder open, "empty" without
// (VS Code's WorkbenchStateContext; Emetos has no multi-root workspaces).
func (w *Workspace) syncWorkbenchState() {
	state := "empty"
	if w.Workspace != nil {
		state = "folder"
	}
	w.Keys.Set("workbenchState", state)
}

// OnFolderChange calls fn, on the thread that called SetFolder, after the folder of the window changed,
// and returns the function that stops it.
func (w *Workspace) OnFolderChange(fn func()) (unsubscribe func()) {
	p := &fn
	w.folderListeners = append(w.folderListeners, p)
	return func() {
		if i := slices.Index(w.folderListeners, p); i >= 0 {
			w.folderListeners = slices.Delete(w.folderListeners, i, i+1)
		}
	}
}

// SetFolder makes the window open another folder, or none (an empty path): the model of the folder, the
// workspace layer of the settings, the watch of the folder and the context key workbenchState follow, and
// the listeners of OnFolderChange are told. It runs on the UI thread. The editors of the window are not
// touched; the caller closes the ones of the old folder first (SPEC §10.11). The error has the tags of
// workspace.Open and of settings.Store.Reload; with an error the window keeps its folder.
func (w *Workspace) SetFolder(ctx context.Context, folder string) error {
	var ws *workspace.Workspace
	if folder != "" {
		cfg := workspace.ConfigFromSettings(w.Settings)
		var err error
		if ws, err = workspace.Open(ctx, folder, workspace.Options{Config: &cfg}); err != nil {
			return err
		}
	}
	w.folderMu.Lock()
	w.Workspace, w.Folder, w.files = ws, "", nil
	if ws != nil {
		w.Folder = ws.Path()
		w.files = w.newFileIndex(ws.Path())
	}
	w.folderMu.Unlock()
	w.syncWorkbenchState()
	settingsPath := ""
	if ws != nil {
		settingsPath = settings.WorkspaceSettingsPath(ws.Path())
	}
	w.watch.mu.Lock()
	w.watch.workspaceSettings = settingsPath
	w.watch.mu.Unlock()
	_, err := w.Settings.SetWorkspacePath(ctx, settingsPath)
	if err != nil {
		w.Process.Logger.Warn("reading the settings of the folder failed", "err", err)
	}
	// the documents that show the settings file of the new folder (and not that of the old one) are the ones read
	w.settingsDocs.rescan()
	w.background().run("Watching the folder", func() error { w.watchFolder(); return nil })
	w.initState(ctx)
	for _, f := range slices.Clone(w.folderListeners) {
		(*f)()
	}
	return nil
}

// followWorkspaceSettings applies the settings of the tree when they change, and restarts the
// watch of the folder when the settings of the watcher change. The change may come from any
// goroutine, and reading folders is slow, so the work runs on a goroutine of its own.
func (w *Workspace) followWorkspaceSettings() {
	w.Settings.OnChange(func(e settings.ChangeEvent) {
		ws := w.currentWorkspace()
		// the list of files for the quick open follows the settings of the file search (it starts a new
		// walk in the background only when they changed)
		if idx := w.FileIndex(); idx != nil && (e.Affects("search", "") || e.Affects("files.exclude", "")) {
			idx.SetConfig(workspace.IndexConfigFromSettings(w.Settings))
		}
		tree := ws != nil && (e.Affects("explorer", "") || e.Affects("files.exclude", ""))
		watch := ws != nil && (e.Affects("files.watcherExclude", "") || e.Affects("files.watcherInclude", ""))
		if !tree && !watch {
			return
		}
		w.background().run("Following the settings of the folder", func() error {
			if tree && ws.SetConfig(workspace.ConfigFromSettings(w.Settings)) {
				if err := ws.Refresh(w.ctx, nil); err != nil {
					w.Process.Logger.Debug("refreshing the folder after a change of settings", "err", err)
				}
			}
			if watch {
				w.watchFolder()
			}
			return nil
		})
	})
}

// watchNotice tells the user what the watcher says: a warning, unless it is the fallback to polling and the dev knob
// DevQuietWatchWarningEnv keeps that one out of the notifications (it is logged by the watcher either way).
func (w *Workspace) watchNotice(n workspace.Notice) {
	if n.Kind == workspace.NoticePollingFallback && w.Process.DevCommandsEnabled() && os.Getenv(DevQuietWatchWarningEnv) == "1" {
		return
	}
	w.Notify.Warn("Emetos", n.Message)
}

// StartWatching starts the watcher of the window: the folder (recursively), the user's
// configuration folder (settings and snippets are read again when their files change), and the
// files that are open outside the folder. It stops with ctx. The targets are added on a goroutine
// (placing the watches reads the folders); the returned channel is closed when that is done.
// Failures of the watcher are logged, and the ones the user should hear of (no inotify, the
// limit of watches) become one warning. It does nothing unless the process was made with
// ProcessOptions.WatchFiles.
func (w *Workspace) StartWatching(ctx context.Context) (ready <-chan struct{}) {
	st := &w.watch
	st.mu.Lock()
	if st.watcher != nil || !w.Process.WatchFiles {
		st.mu.Unlock()
		done := make(chan struct{})
		close(done)
		return done
	}
	st.ctx = ctx
	st.watcher = workspace.NewWatcher(ctx, workspace.WatcherOptions{
		OnEvents: func(events []workspace.Event) { w.onFileEvents(ctx, events) },
		OnNotice: w.watchNotice,
		Logger:   w.Process.Logger,
	})
	if st.made == nil {
		st.made = make(chan struct{})
	}
	close(st.made) // the watches asked for before (extensionWatch) go on
	st.mu.Unlock()
	done := make(chan struct{})
	w.background().run("Starting the watches", func() error {
		defer close(done) // closed also when the work panics (SPEC §13), so that nobody waits for ever
		w.watchFolder()
		w.watchUserFolder()
		for _, doc := range w.Documents.All() {
			if path, ok := filePath(doc.URI().Scheme, doc.URI().Path); ok {
				w.followFile(path)
			}
		}
		return nil
	})
	return done
}

// Watcher is the watcher of the window, nil until StartWatching.
func (w *Workspace) Watcher() *workspace.Watcher {
	w.watch.mu.Lock()
	defer w.watch.mu.Unlock()
	return w.watch.watcher
}

// willWatch tells whether the window starts a watcher (StartWatching): a window of a process that watches files, not a headless view
// of Remote Work and not the tab of an extension, whose shells never start one.
func (w *Workspace) willWatch() bool { return w.Process.WatchFiles && !w.isView() && w.ext == nil }

// waitWatcher returns the watcher of the window, waiting for StartWatching when the window will start one and has not yet: the
// extensions are activated before the shell starts the watcher, and a watch they ask for in between must not fail (SPEC §10.15:
// a repository of the Git extension asked before it and was left with no watch, so files changed outside Emetos were never shown).
// It returns nil at once for a window that never watches, and when ctx ends first. Call it from a goroutine, not the UI thread.
func (w *Workspace) waitWatcher(ctx context.Context) *workspace.Watcher {
	st := &w.watch
	st.mu.Lock()
	if st.watcher != nil || !w.willWatch() {
		defer st.mu.Unlock()
		return st.watcher
	}
	if st.made == nil {
		st.made = make(chan struct{})
	}
	made := st.made
	st.mu.Unlock()
	select {
	case <-made:
		return w.Watcher()
	case <-ctx.Done():
		return nil
	}
}

// watchFolder (re)starts the targets of the folder: the folder itself and the paths of
// files.watcherInclude, with files.watcherExclude.
func (w *Workspace) watchFolder() {
	ws := w.currentWorkspace()
	st := &w.watch
	st.mu.Lock()
	watcher, ctx := st.watcher, st.ctx
	old := st.folder
	st.folder = nil
	st.mu.Unlock()
	if watcher == nil {
		return
	}
	for _, stop := range old {
		stop()
	}
	if ws == nil {
		return // a window with no folder watches none
	}
	cfg := workspace.WatchSettingsFromSettings(w.Settings)
	folder := ws.Path()
	paths := []string{folder}
	for _, p := range cfg.Include {
		if !filepath.IsAbs(p) {
			p = filepath.Join(folder, p)
		} else if p = filepath.Clean(p); p != folder && !strings.HasPrefix(p, folder+string(filepath.Separator)) {
			continue // VS Code only takes the absolute paths that are in the folder
		}
		if !contains(paths, p) {
			paths = append(paths, p)
		}
	}
	var stops []func()
	for _, p := range paths {
		stop, err := watcher.Watch(ctx, workspace.Target{Path: p, Recursive: true, Exclude: cfg.Exclude})
		if err != nil {
			w.Process.Logger.Warn("cannot watch the folder", "path", p, "err", err)
			continue
		}
		stops = append(stops, stop)
	}
	st.mu.Lock()
	st.folder = stops
	st.mu.Unlock()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// watchUserFolder watches the folder of the user's configuration, where settings.json and the
// snippets are. The folder is made if it is not there, so that a settings.json written later is
// seen.
func (w *Workspace) watchUserFolder() {
	st := &w.watch
	st.mu.Lock()
	watcher, ctx, dir := st.watcher, st.ctx, st.userDir
	oldStop := st.userStop
	st.userStop = nil
	st.mu.Unlock()
	if oldStop != nil {
		oldStop() // the folder of the profile the window had
	}
	if watcher == nil || dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.Process.Logger.Warn("cannot make the configuration folder", "path", dir, "err", err)
		return
	}
	stop, err := watcher.Watch(ctx, workspace.Target{Path: dir, Recursive: true})
	if err != nil {
		w.Process.Logger.Warn("cannot watch the configuration folder", "path", dir, "err", err)
		return
	}
	st.mu.Lock()
	if st.userDir != dir || st.userStop != nil {
		// the profile changed again while the folder was being watched: the newer watch is the one that counts
		st.mu.Unlock()
		stop()
		return
	}
	st.userStop = stop
	st.mu.Unlock()
}

// followFile watches a file that is open, if it is outside the folder of the window (the folder
// is watched as a whole).
func (w *Workspace) followFile(path string) {
	st := &w.watch
	path = filepath.Clean(path)
	if ws := w.currentWorkspace(); ws != nil && (path == ws.Path() || strings.HasPrefix(path, ws.Path()+string(filepath.Separator))) {
		return
	}
	st.mu.Lock()
	watcher, ctx := st.watcher, st.ctx
	if watcher == nil {
		st.mu.Unlock()
		return // StartWatching goes through the open documents
	}
	if st.files == nil {
		st.files = map[string]func(){}
	}
	if _, ok := st.files[path]; ok {
		st.mu.Unlock()
		return
	}
	st.files[path] = nil
	st.mu.Unlock()
	stop, err := watcher.Watch(ctx, workspace.Target{Path: path, File: true})
	st.mu.Lock()
	defer st.mu.Unlock()
	if err != nil {
		delete(st.files, path)
		w.Process.Logger.Debug("cannot watch an open file", "path", path, "err", err)
		return
	}
	if _, still := st.files[path]; !still { // closed meanwhile
		stop()
		return
	}
	st.files[path] = stop
}

// unfollowFile stops watching a file that was closed.
func (w *Workspace) unfollowFile(path string) {
	st := &w.watch
	path = filepath.Clean(path)
	st.mu.Lock()
	stop, ok := st.files[path]
	delete(st.files, path)
	st.mu.Unlock()
	if ok && stop != nil {
		stop()
	}
}

// filePath tells the path of a document that is a file.
func filePath(scheme, path string) (string, bool) {
	return path, scheme == "file" && path != ""
}

// onFileEvents handles a batch of events of the watcher, on the goroutine of the watcher: it
// reads the settings and the snippets again when their files changed, and updates the tree of
// the folder.
func (w *Workspace) onFileEvents(ctx context.Context, events []workspace.Event) {
	st := &w.watch
	st.mu.Lock()
	userSettings, workspaceSettings, userKeybindings := st.userSettings, st.workspaceSettings, st.userKeybindings
	st.mu.Unlock()
	var settingsChanged, snippetsChanged, keybindingsChanged bool
	snippetsDir := w.Snippets.Dir()
	touches := func(p, file string) bool { return file != "" && (p == file || isBelow(file, p)) }
	for _, e := range events {
		for _, p := range []string{e.Path, e.OldPath} {
			if p == "" {
				continue
			}
			// a rescan or a folder that was deleted or renamed covers the files below it
			if touches(p, userSettings) || touches(p, workspaceSettings) {
				settingsChanged = true
			}
			if touches(p, userKeybindings) {
				keybindingsChanged = true
			}
			if snippetsDir != "" && (p == snippetsDir || isBelow(p, snippetsDir) || isBelow(snippetsDir, p)) {
				snippetsChanged = true
			}
		}
	}
	if settingsChanged {
		if _, err := w.Settings.Reload(ctx); err != nil {
			w.Process.Logger.Warn("reading the settings again failed", "err", err)
		}
	}
	if keybindingsChanged && w.userKeys != nil {
		w.userKeys.reload(ctx, true)
	}
	if snippetsChanged {
		if err := w.Snippets.Reload(ctx); err != nil {
			w.Process.Logger.Warn("reading the snippets again failed", "err", err)
		}
	}
	if ws := w.currentWorkspace(); ws != nil {
		ws.Apply(ctx, events)
	}
	if idx := w.FileIndex(); idx != nil {
		idx.Apply(ctx, events)
	}
	w.eventMu.Lock()
	listeners := slices.Clone(w.eventListeners)
	w.eventMu.Unlock()
	for _, f := range listeners {
		(*f)(events)
	}
}

// OnFileEvents calls fn with each batch of events of the watcher, after they were applied to the tree, on the
// goroutine of the watcher (the shell hands them to the UI thread). It returns the function that stops it.
func (w *Workspace) OnFileEvents(fn func([]workspace.Event)) (unsubscribe func()) {
	p := &fn
	w.eventMu.Lock()
	w.eventListeners = append(w.eventListeners, p)
	w.eventMu.Unlock()
	return func() {
		w.eventMu.Lock()
		defer w.eventMu.Unlock()
		if i := slices.Index(w.eventListeners, p); i >= 0 {
			w.eventListeners = slices.Delete(w.eventListeners, i, i+1)
		}
	}
}

// isBelow tells whether path is inside dir.
func isBelow(path, dir string) bool {
	return len(path) > len(dir) && strings.HasPrefix(path, dir) && path[len(dir)] == filepath.Separator
}

// settingsPaths remembers the files the watcher reloads.
func (w *Workspace) rememberSettingsPaths(userSettings string, p *Process) {
	st := &w.watch
	st.userSettings = userSettings
	if w.userKeys != nil {
		st.userKeybindings = w.userKeys.filePath()
	}
	if w.Folder != "" {
		st.workspaceSettings = settings.WorkspaceSettingsPath(w.Folder)
	}
	if dir, err := p.Paths.ConfigDir(w.Profile()); err == nil {
		st.userDir = dir
	}
}
