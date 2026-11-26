package app

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/rm4n0s/errors"
	"github.com/rm4n0s/glutter/services"
	"github.com/rm4n0s/glutter/ui"
	"github.com/rm4n0s/glutter/widgets"

	"github.com/rm4n0s/emetos/internal/core/document"
	"github.com/rm4n0s/emetos/internal/core/editorgroup"
	"github.com/rm4n0s/emetos/internal/core/ipc"
	"github.com/rm4n0s/emetos/internal/core/settings"
	"github.com/rm4n0s/emetos/internal/core/storage"
)

// Window tabs and workspaces in one window (SPEC §10.14, D17).
//
// Workspaces is the manager of the window tabs of the process: the tabs in the order of the strip, which one is active,
// the order they were active in, and what opens, activates, moves, replaces and closes a tab. Emetos has one Glutter
// window (the implicit window of RunApp); the manager shows the tabs in it (tabsHost), and no other window is ever made.
// Everything the manager does to tabs runs on the UI thread; the list is guarded by a mutex because the settings of one
// workspace are propagated to the others from the goroutine that changed them.
//
// What the process shares: the registries of settings, commands (as definitions), menus, views and default keys, the
// themes, the languages and grammars, the snippets, the UI state store (the recently opened lists and the state files)
// and the launcher. What each workspace has of its own: a fork of the command registry, the notifications, the settings
// store (with the layer of its folder), the documents, the groups, the layout, the quick input, the watcher, the file
// index, the backups and the state of the workspace.

// TabKind is what a window tab holds. The strip, the restore, the tray and the keys work on tabs, never on folders: a
// tab of a kind that holds none behaves as the others do.
type TabKind int

const (
	// TabWorkspace is a tab that holds a workspace: a folder or none, with its profile and every service of
	// Workspace.
	TabWorkspace TabKind = iota
	// TabExtension is a tab that holds the widget of an extension in place of a workbench (SPEC §10.15, step 11.7). Its
	// Workspace is the host of the services of the tab (commands, keys, notifications, quick input, settings), with no
	// folder and no documents, and its scope in the extension host is the scope of the kind (extension.ScopeWindowTab).
	TabExtension
)

// String is the name of the kind as the state file writes it; the tab of an extension is written with the id of its
// kind (WindowTab.KindID).
func (k TabKind) String() string {
	switch k {
	case TabWorkspace:
		return storage.TabKindWorkspace
	case TabExtension:
		return "extension"
	}
	return "unknown"
}

// WindowTab is a tab of the window (SPEC §10.14): a workspace, or the tab of an extension (step 11.7). The tab is what
// the strip shows, what the restore brings back and what the keys switch between; its Workspace is what it holds.
type WindowTab struct {
	// seq numbers the tabs in the order they were made; it never changes, even when the tab opens another folder.
	seq int
	// id is the stable id of the tab (storage.NewTabID); it stays the same when the tab opens another folder.
	id   string
	kind TabKind
	// ws is the workspace of the tab now (opening another folder in the tab replaces it); nil for a kind that holds none.
	ws *Workspace
	// page makes the page of the shell for the workspace the tab has now.
	page func() widgets.Widget
	// key keeps the state of the widgets of the tab when the tabs are reordered or one in front of it closes.
	key *widgets.GlobalKey[*tabSlotState]
	// hosted is true for a tab the manager shows in the window; a workspace that is shown on its own (the test of a
	// workspace) is adopted as an unhosted tab, so that the lists and the quit flow know it.
	hosted bool
	// focus is the widget that had the keyboard focus in the tab when it was left, to give it back (restoreFocus).
	focus *widgets.FocusNode
	// gone is true once the tab left the list for good.
	gone bool
}

// ID is the stable id of the tab.
func (t *WindowTab) ID() string { return t.id }

// Kind is what the tab holds.
func (t *WindowTab) Kind() TabKind { return t.kind }

// KindID is the id of the kind of the window tab of an extension (emetos.remotework.tab); empty for a workspace.
func (t *WindowTab) KindID() string {
	if t.ws != nil && t.ws.ext != nil {
		return t.ws.ext.kind.Spec.ID
	}
	return ""
}

// Workspace is the workspace of the tab, or nil for a kind of tab that holds none.
func (t *WindowTab) Workspace() *Workspace { return t.ws }

// Workspaces is the manager of the window tabs of a process (Process.Workspaces).
type Workspaces struct {
	p *Process

	mu    sync.Mutex
	tabs  []*WindowTab // in the order of the strip
	order []*WindowTab // in the order they were active, the most recent last
	seq   int

	// Quit, when set, ends the application in place of the binding (tests count its calls). A Workspace's own Quit
	// is asked first.
	Quit func()

	// post is the binding's Post once the manager is bound (bind), read on any goroutine under postMu (poster).
	postMu sync.Mutex
	post   func(func())
	// holding tells that the program has started (start) and is not bound yet, and held is what the extensions handed to the UI
	// thread meanwhile (holdForUI), in order; bind hands it to the binding. Both are read and written under postMu.
	holding bool
	held    []func()

	// The rest is used on the UI thread only.
	ctx     context.Context
	binding *widgets.WidgetsBinding
	// host is the widget that shows the tabs; nil until it is mounted.
	host *tabsHostState
	// quitting is true from the first question of a quit until it is cancelled or the application ends.
	quitting bool
	// savedNotes is the export of the text of the removed extensions, until the application is bound (savednotes.go).
	savedNotes *savedNotesRun
	observer   *workspacesObserver
	// watch is true when the cancellation of ctx is the signal that ends the program (Run).
	watch bool
	// listeners are told when the tabs change: opened, closed, moved, activated or renamed.
	listeners []*func()
	// tray is the system tray and the hiding of the window (tray.go).
	tray trayState
	// keyEvent is the key event that the dispatchers of the tabs saw last, and keyOwner the tab that was the active one
	// when it first reached one (Workspace.usesKey).
	keyEvent services.KeyEvent
	keyOwner *WindowTab
	// reqs checks what the extensions need from the system, for the pages that show it; nil until a page first needs it
	// (requirements.go).
	reqs *windowRequirements
}

func newWorkspaces(p *Process) *Workspaces { return &Workspaces{p: p} }

// Tabs lists the window tabs in the order of the strip.
func (m *Workspaces) Tabs() []*WindowTab {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tabs)
}

// All lists the workspaces of the tabs in the order of the strip.
func (m *Workspaces) All() []*Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Workspace, 0, len(m.tabs))
	for _, t := range m.tabs {
		if t.ws != nil {
			out = append(out, t.ws)
		}
	}
	return out
}

// Count is how many tabs are open.
func (m *Workspaces) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.tabs)
}

// ActiveTab is the tab that is shown, or nil when there is none.
func (m *Workspaces) ActiveTab() *WindowTab {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.order) == 0 {
		return nil
	}
	return m.order[len(m.order)-1]
}

// launchTarget is the workspace a launch of the command line acts on: the active tab's, or, when the active tab is the
// tab of an extension, the workspace tab used last; nil when no workspace tab is open.
func (m *Workspaces) launchTarget() *Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.order) - 1; i >= 0; i-- {
		if w := m.order[i].ws; w != nil && w.ext == nil {
			return w
		}
	}
	return nil
}

// Active is the workspace of the active tab, or nil when there is none (or it holds none).
func (m *Workspaces) Active() *Workspace {
	if t := m.ActiveTab(); t != nil {
		return t.ws
	}
	return nil
}

// IndexOf is the place of a tab in the strip, or -1.
func (m *Workspaces) IndexOf(t *WindowTab) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Index(m.tabs, t)
}

// OnChange calls fn, on the UI thread, after the tabs changed (opened, closed, moved, activated, or a tab got another
// folder or profile), and returns the function that stops it.
func (m *Workspaces) OnChange(fn func()) (unsubscribe func()) {
	p := &fn
	m.mu.Lock()
	m.listeners = append(m.listeners, p)
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.listeners = slices.DeleteFunc(m.listeners, func(x *func()) bool { return x == p })
	}
}

// changed tells the listeners that the tabs changed.
func (m *Workspaces) changed() {
	m.syncKeys()
	m.mu.Lock()
	listeners := slices.Clone(m.listeners)
	m.mu.Unlock()
	for _, f := range listeners {
		(*f)()
	}
}

// tabOf is the tab that holds a workspace, or nil.
func (m *Workspaces) tabOf(w *Workspace) *WindowTab {
	m.mu.Lock()
	defer m.mu.Unlock()
	return w.tab
}

// newTabID makes the id of a new tab; the tab count stands in when the system has no randomness.
func (m *Workspaces) newTabID() string {
	id, err := storage.NewTabID()
	if err != nil {
		m.p.Logger.Warn("a tab id could not be made at random", "err", err)
		m.mu.Lock()
		defer m.mu.Unlock()
		return fmt.Sprintf("%016x", m.seq)
	}
	return id
}

// insert puts a tab into the list at a place (clamped); it does not become the active one unless it is the only one.
func (m *Workspaces) insert(t *WindowTab, at int) {
	m.mu.Lock()
	m.seq++
	t.seq = m.seq
	at = max(0, min(at, len(m.tabs)))
	m.tabs = slices.Insert(m.tabs, at, t)
	if len(m.order) == 0 {
		m.order = append(m.order, t)
	} else {
		// a tab that is not active yet is the oldest of the order, so that closing the active one does not skip to it
		m.order = slices.Insert(m.order, 0, t)
	}
	m.mu.Unlock()
	if t.ws != nil {
		t.ws.tab = t
		t.ws.setManager(m)
		m.followUserSettings(t.ws)
	}
}

// poster is the binding's Post, or nil before the manager is bound; safe on any goroutine.
func (m *Workspaces) poster() func(func()) {
	m.postMu.Lock()
	defer m.postMu.Unlock()
	return m.post
}

// holdForUI keeps f for the UI thread while the program has started and has no binding yet, and tells whether it did. Before this,
// a function that an extension posted from a goroutine of its own during the start (Git, once it has found its program) ran on that
// goroutine, beside the others and beside the start itself. It is safe on any goroutine.
func (m *Workspaces) holdForUI(f func()) bool {
	m.postMu.Lock()
	defer m.postMu.Unlock()
	if !m.holding {
		return false
	}
	m.held = append(m.held, f)
	return true
}

// register adopts a workspace that is shown on its own (the shell of a workspace that no tab holds), so that the lists,
// the quit flow and the launches know it. A workspace of a tab is there already.
func (m *Workspaces) register(w *Workspace) *WindowTab {
	m.mu.Lock()
	if w.tab != nil {
		t := w.tab
		m.mu.Unlock()
		return t
	}
	m.mu.Unlock()
	t := &WindowTab{kind: TabWorkspace, ws: w, id: m.newTabID()}
	m.insert(t, len(m.Tabs()))
	m.Activate(t)
	m.syncTabs()
	m.syncKeys()
	return t
}

// followUserSettings makes a change of the user's settings in one workspace reach the others: each workspace has a
// store of its own (it has the layer of its folder), all over the same settings.json, and the file watcher of each
// reloads it when the file changes; this does it at once, so that a workspace with no watcher (and a change made
// through one store) is not left behind. A reload that changes nothing tells nobody, which ends the chain.
func (m *Workspaces) followUserSettings(w *Workspace) {
	stop := w.Settings.OnChange(func(e settings.ChangeEvent) {
		if !slices.Contains(e.Targets, settings.TargetUser) {
			return
		}
		profile := w.Profile()
		for _, other := range m.All() {
			// a workspace of another profile has another settings.json
			if other == w || other.Profile() != profile {
				continue
			}
			if _, err := other.Settings.Reload(m.ctxOr()); err != nil {
				m.p.Logger.Warn("reading the settings again failed", "err", err)
			}
		}
	})
	w.stops = append(w.stops, stop)
}

// unregister takes the tab of a workspace out of the list when its widgets are gone. The list of the open tabs in the
// state is not changed: the tabs that are open when the application quits stay in it (SPEC §10.10); the ones that the
// user closes leave it in removeTab.
func (m *Workspaces) unregister(w *Workspace) (last bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := w.tab
	if t == nil {
		return len(m.tabs) == 0
	}
	w.tab = nil
	w.setManager(nil)
	m.tabs = slices.DeleteFunc(m.tabs, func(x *WindowTab) bool { return x == t })
	m.order = slices.DeleteFunc(m.order, func(x *WindowTab) bool { return x == t })
	return len(m.tabs) == 0
}

// ctxOr is the context of the manager, or a background one before the application runs.
func (m *Workspaces) ctxOr() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

// syncTabs writes the list of the open tabs and the active one to the global state. The tab of an extension is written
// with its kind, its title and the state its content saves now.
func (m *Workspaces) syncTabs() {
	var list []storage.WorkspaceTab
	for _, t := range m.Tabs() {
		switch w := t.ws; {
		case w == nil:
		case w.ext != nil:
			list = append(list, storage.WorkspaceTab{ID: t.id, Kind: w.ext.kind.Spec.ID, Title: w.ext.title, State: w.currentExtState()})
		case w.stateID != "":
			list = append(list, storage.WorkspaceTab{ID: t.id, StateID: w.stateID, Folder: w.Folder, Profile: w.Profile()})
		}
	}
	active := ""
	var folder *string
	if t := m.ActiveTab(); t != nil && t.ws != nil {
		active = t.id
		if t.ws.ext == nil {
			f := t.ws.Folder
			folder = &f
		}
	}
	err := m.p.State.UpdateGlobal(m.ctxOr(), func(g *storage.GlobalState) bool {
		changed := false
		if !slices.EqualFunc(g.WorkspaceTabs, list, sameStoredTab) {
			g.WorkspaceTabs, changed = list, true
		}
		if len(g.OpenWindows) > 0 {
			g.OpenWindows, changed = nil, true
		}
		if active != "" && g.ActiveWorkspaceTab != active {
			g.ActiveWorkspaceTab, changed = active, true
		}
		if folder != nil && (g.LastWindow == nil || g.LastWindow.Folder != *folder) {
			g.LastWindow, changed = &storage.LastWindow{Folder: *folder}, true
		}
		return changed
	})
	if err != nil {
		m.p.Logger.Warn("the global UI state could not be used", "err", err)
	}
}

// sameStoredTab tells whether two entries of the list of the open tabs are the same.
func sameStoredTab(a, b storage.WorkspaceTab) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.StateID == b.StateID && a.Folder == b.Folder && a.Profile == b.Profile &&
		a.Title == b.Title && bytes.Equal(a.State, b.State)
}

// Tab is the window tab that holds the workspace, or nil for a workspace that no tab holds.
func (w *Workspace) Tab() *WindowTab { return w.tab }

// managed tells whether the workspace is shown by the manager of the tabs, not on its own.
func (w *Workspace) managed() bool { return w.tab != nil && w.tab.hosted }

// activeTab tells whether the workspace is the one the window shows. A workspace that is shown on its own is.
func (w *Workspace) activeTab() bool {
	if !w.managed() {
		return true
	}
	return w.Process.Workspaces.ActiveTab() == w.tab
}

// usesKey tells whether the workspace is the one that uses a key event: the one whose tab was the active tab when the event
// first reached a dispatcher. Glutter gives every early handler the event, the handlers of all the tabs, so a key that
// changes the active tab (Next Workspace Tab, New Workspace Tab) would be used again by the dispatcher of the tab it
// went to, and again by the next one. The dispatcher of a workspace that is shown on its own uses every key.
func (w *Workspace) usesKey(e services.KeyEvent) bool {
	m := w.Process.Workspaces
	tab := m.tabOf(w)
	if tab == nil || !tab.hosted {
		return true
	}
	if m.keyEvent != e {
		m.keyEvent, m.keyOwner = e, m.ActiveTab()
	}
	return m.keyOwner == tab
}

// folderNote is told by a workspace whose state id or folder changed.
func (m *Workspaces) folderNote(w *Workspace) {
	if w.tab != nil {
		m.syncTabs()
		m.changed()
	}
}

// workspaceForFolder is the workspace that has the folder open (compared through links), or nil.
func (m *Workspaces) workspaceForFolder(folder string) *Workspace {
	if folder == "" {
		return nil
	}
	for _, w := range m.All() {
		if sameFolder(w.Folder, folder) {
			return w
		}
	}
	return nil
}

// stateIDTaken tells whether a live workspace has the state id.
func (m *Workspaces) stateIDTaken(id string) bool {
	for _, w := range m.All() {
		if w.stateID == id {
			return true
		}
	}
	return false
}

// freshEmptyID makes the id of the state of a workspace without a folder that has no state yet.
func (m *Workspaces) freshEmptyID() (string, error) {
	for range 16 {
		id, err := storage.NewEmptyWindowID()
		if err != nil {
			return "", err
		}
		if !m.stateIDTaken(id) {
			return id, nil
		}
	}
	return "", errors.New("WindowIDUnavailable", "no unused window id was found")
}

// ---- binding to the application ----

// workspacesObserver follows what the platform tells the whole application.
type workspacesObserver struct {
	widgets.WidgetsBindingObserverBase
	m *Workspaces
}

// DidRequestAppExit is a request to exit the application, from the application or the platform (the system, a
// signal handler of the desktop): it is a quit, with the questions of every tab. The close button of the window is not
// one: Glutter gives it to the delegate of the implicit window (closeDelegate), which hides the window to the tray or
// quits. The answer is always cancel; the application ends itself once every tab has agreed.
func (o *workspacesObserver) DidRequestAppExit() ui.AppExitResponse {
	o.m.RequestQuit(o.m.Active())
	return ui.AppExitResponseCancel
}

// bind connects the manager to the application: the requests to exit, the launcher and the controller of the window.
// It is called by the host of the tabs (and by the shell of a workspace that is shown on its own), and is safe to
// call again.
func (m *Workspaces) bind(binding *widgets.WidgetsBinding) {
	if m.binding != nil {
		return
	}
	m.binding = binding
	m.postMu.Lock()
	m.post = binding.Post
	// what the extensions handed over before there was a UI thread to run it runs there now, in the order it came (under the lock,
	// so that nothing handed over from now on gets ahead of it)
	for _, f := range m.held {
		binding.Post(f)
	}
	m.held, m.holding = nil, false
	m.postMu.Unlock()
	m.startSavedNotes(binding.Post)
	m.observer = &workspacesObserver{m: m}
	binding.AddObserver(m.observer)
	if l := m.p.Launcher; l != nil {
		l.attach(m, binding.Post)
	}
	if m.watch {
		m.watchSignal(m.ctx, binding)
		m.startDevServer()
	}
	// the close button of the window reaches the manager as a close request of the window, not as a request to exit
	binding.WindowingOwner().SetImplicitWindowDelegate(closeDelegate{m})
	if c, ok := m.implicitController(); ok {
		for _, w := range m.All() {
			if w.controller == nil {
				w.controller = c
			}
		}
	}
}

// watchSignal turns the cancellation of the context of Run (the signal that ends the program) into a quit without
// questions: the backups of the unsaved documents of every tab are written (all together within backupExitTimeout;
// a backup that fails is logged and the quit goes on), the state of every tab is written, and the application is ended
// as a quit that was agreed to ends it. Run ends the event loop on its own only when this does not come in time
// (runContext).
func (m *Workspaces) watchSignal(ctx context.Context, binding *widgets.WidgetsBinding) {
	m.p.background().run("Waiting for the signal that ends the program", func() error {
		<-ctx.Done()
		binding.Post(func() {
			m.quitting = true // a quit that asks is not started now
			bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backupExitTimeout)
			defer cancel()
			for _, w := range m.All() {
				if s := w.shell; s != nil && s.Mounted() && w.ext == nil {
					s.backupOnSignal(bctx)
					s.flushState()
				}
			}
			m.syncTabs()
			binding.ExitApplication(ui.AppExitTypeRequired)
		})
		return nil
	})
}

// implicitController is the controller of the window.
func (m *Workspaces) implicitController() (*widgets.RegularWindowController, bool) {
	if m.binding == nil {
		return nil, false
	}
	return m.binding.WindowingOwner().ImplicitWindowController()
}

// ---- opening tabs ----

// WorkspaceSpec says how a workspace tab opens.
type WorkspaceSpec struct {
	// Folder is the folder to open; empty for a tab without one.
	Folder string
	// TabID is the id of the tab that comes back (from the list of the open tabs); empty makes a new one.
	TabID string
	// StateID is the id of the state of a workspace without a folder that comes back (from the list of the open
	// tabs); empty makes a new one, which has no state to restore.
	StateID string
	// Profile is the name of the profile the workspace uses ("Default" for the default profile), made empty when it
	// does not exist (SPEC §10.12); empty is the profile last used with the folder, else the default profile.
	Profile string
	// Files are opened in the workspace after its saved editors, the first of them shown.
	Files []string
	// Launch is the command line of the launch that opens the workspace, for the notices of the parts it does not do
	// yet.
	Launch *ipc.OpenArgs
	// Steps are the dev commands to run once the workspace is up.
	Steps []DevStep
	// Extension, when set, makes the spec the tab of an extension instead of a workspace: the other fields, but TabID and
	// Steps, are not used.
	Extension *ExtensionTabSpec
}

// preparedWorkspace is a workspace that is made and restored, and waits for its tab.
type preparedWorkspace struct {
	ws       *Workspace
	tabID    string
	geometry *storage.Geometry
	docs     []*document.Document
	blocked  string
	steps    []DevStep
	// ext is the extension tab a prepared tab of an extension holds; nil for a workspace.
	ext *extTab
}

// prepare makes a workspace for a spec and restores its state; nothing is on screen yet. The error has the tags of
// NewWorkspace.
func (m *Workspaces) prepare(ctx context.Context, spec WorkspaceSpec, from *Workspace) (*preparedWorkspace, error) {
	if spec.Extension != nil {
		return m.prepareExtension(ctx, spec, from)
	}
	o := workspaceOptions{folder: spec.Folder, stateID: spec.StateID, from: from}
	var profileProblem error
	o.profile, profileProblem = m.workspaceProfile(ctx, spec)
	if spec.Folder == "" && o.stateID == "" {
		id, err := m.freshEmptyID()
		if err != nil {
			m.p.Logger.Warn("the workspace keeps no UI state", "err", err)
		}
		o.stateID = id
	}
	ws, err := newWorkspace(ctx, m.p, o)
	if err != nil {
		return nil, err
	}
	ws.startup = spec.Launch
	if profileProblem != nil {
		ws.Notify.Warn("Emetos", fmt.Sprintf(ProfileCreateFailedNotice, spec.Profile, describe(profileProblem)))
	}
	geometry := ws.PrepareRestore(ctx)
	docs, blocked := ws.openStartupFiles(ctx, spec.Files)
	return &preparedWorkspace{ws: ws, tabID: spec.TabID, geometry: geometry, docs: docs, blocked: blocked, steps: spec.Steps}, nil
}

// openStartupFiles opens the files of a command line in the workspace, before it is shown: a file that cannot be
// opened is reported, a file that looks binary is offered with a button in place of the editor.
func (w *Workspace) openStartupFiles(ctx context.Context, files []string) (shown []*document.Document, blocked string) {
	for _, path := range files {
		// a file that a file editor of an extension is the editor of opens in it when the shell is made (SPEC §10.37)
		if id := w.fileEditorFor(path); id != "" {
			w.startupFileEditors = append(w.startupFileEditors, startupFileEditor{path: path, editor: id})
			continue
		}
		doc, err := w.Documents.OpenFile(ctx, path, document.NewOptions())
		if err != nil {
			if isBinaryError(err) {
				if len(shown) == 0 && blocked == "" {
					blocked = path
				}
				continue
			}
			w.Notify.Error("Emetos", "Cannot open "+path+": "+describe(err))
			continue
		}
		shown = append(shown, doc)
	}
	return shown, blocked
}

// pageOf makes the function that makes the page of the shell of a prepared workspace.
func (m *Workspaces) pageOf(pw *preparedWorkspace) func() widgets.Widget {
	return func() widgets.Widget {
		sh := newShell(m.ctxOr(), pw.docs, pw.steps)
		sh.blocked = pw.blocked
		return sh
	}
}

// addTab makes the tab of a prepared workspace and puts it into the list at a place.
func (m *Workspaces) addTab(pw *preparedWorkspace, at int) *WindowTab {
	id := pw.tabID
	if id == "" {
		id = m.newTabID()
	}
	kind := TabWorkspace
	if pw.ext != nil {
		kind = TabExtension
	}
	t := &WindowTab{kind: kind, ws: pw.ws, id: id, page: m.pageOf(pw), hosted: true}
	t.key = widgets.NewGlobalKey[*tabSlotState]()
	m.insert(t, at)
	m.syncTabs()
	m.refreshHost()
	m.changed()
	return t
}

// start decides which tabs open (the command line, the tabs of the last session: startupPlan), makes them all and
// returns the one that is shown first; the caller shows the window (hostWidget). The error is that of NewWorkspace,
// when no tab could be made; a tab that cannot be made when others can is reported in the notifications of the first.
func (m *Workspaces) start(ctx context.Context, opts Options) (*preparedWorkspace, error) {
	// the extensions of the workspaces start now, and the binding exists only with the first frame: what they hand to the UI thread
	// until then waits for it
	m.postMu.Lock()
	m.holding = m.post == nil
	m.postMu.Unlock()
	plan, active := m.p.startupPlan(ctx, opts)
	var shown *preparedWorkspace
	var firstErr error
	var failures []string
	for i, spec := range plan {
		pw, err := m.prepare(ctx, spec, nil)
		if err != nil {
			m.p.Logger.Warn("a workspace cannot be restored", "folder", spec.Folder, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			failures = append(failures, "Cannot open a workspace"+folderSuffix(spec.Folder)+": "+describe(err))
			continue
		}
		t := m.addTab(pw, len(m.Tabs()))
		if shown == nil || i == active {
			shown = pw
			m.Activate(t)
		}
	}
	if shown == nil {
		return nil, firstErr
	}
	for _, f := range failures {
		shown.ws.Notify.Error("Emetos", f)
	}
	m.p.WarmGrammars(ctx, shown.ws.Settings, shown.startupDocuments())
	return shown, nil
}

// startupDocuments are the documents the window opens with, before it is shown: those of the command line, the
// editors that came back and the documents restored from backups.
func (pw *preparedWorkspace) startupDocuments() []*document.Document {
	docs := slices.Clone(pw.docs)
	if r := pw.ws.restored; r != nil {
		docs = slices.AppendSeq(docs, maps.Values(r.docs))
		docs = append(docs, r.extra...)
	}
	return docs
}

// Open opens a workspace in a new tab, after the active one, and makes it the active tab, or, when a tab has the folder
// already, makes that tab the active one. It must run on the UI thread. The error is that of NewWorkspace.
func (m *Workspaces) Open(spec WorkspaceSpec) (*Workspace, error) {
	return m.openFrom(spec, m.Active())
}

func (m *Workspaces) openFrom(spec WorkspaceSpec, from *Workspace) (*Workspace, error) {
	if w := m.workspaceForFolder(spec.Folder); w != nil {
		w.Raise()
		return w, nil
	}
	pw, err := m.prepare(m.ctxOr(), spec, from)
	if err != nil {
		return nil, err
	}
	at := len(m.Tabs())
	if t := m.ActiveTab(); t != nil {
		at = m.IndexOf(t) + 1
	}
	t := m.addTab(pw, at)
	if c, ok := m.implicitController(); ok {
		pw.ws.controller = c
	}
	m.Activate(t)
	return pw.ws, nil
}

// folderSuffix is " for <folder>" for a workspace with a folder.
func folderSuffix(folder string) string {
	if folder == "" {
		return ""
	}
	return " for " + folder
}

// NewTab opens a tab without a folder, with nothing in it and no state to restore, as New Workspace Tab does
// (workbench.action.newWindow). The error is that of Open.
func (m *Workspaces) NewTab() (*Workspace, error) { return m.Open(WorkspaceSpec{}) }

// ---- activating and moving tabs ----

// Activate makes a tab the active one: its workbench is shown, its tickers run, and the keyboard focus goes to what
// had it in the tab; the tab that was active stops ticking and painting, keeps everything else, and counts as having
// lost the focus for auto save (files.autoSave onWindowChange). It reports false for a tab that is not in the list.
func (m *Workspaces) Activate(t *WindowTab) bool {
	m.mu.Lock()
	if t == nil || t.gone || !slices.Contains(m.tabs, t) {
		m.mu.Unlock()
		return false
	}
	var prev *WindowTab
	if n := len(m.order); n > 0 {
		prev = m.order[n-1]
	}
	if prev == t {
		m.mu.Unlock()
		return true
	}
	m.order = append(slices.DeleteFunc(m.order, func(x *WindowTab) bool { return x == t }), t)
	m.mu.Unlock()
	if prev != nil {
		m.leave(prev)
	}
	m.syncTabs()
	m.pushTitle(t)
	m.refreshHost()
	m.restoreFocus(t)
	m.changed()
	return true
}

// ActivateIndex makes the tab at a place of the strip the active one; it reports false for a place with no tab.
func (m *Workspaces) ActivateIndex(i int) bool {
	tabs := m.Tabs()
	if i < 0 || i >= len(tabs) {
		return false
	}
	return m.Activate(tabs[i])
}

// leave is what happens to the tab that stops being the active one: where its keyboard focus was is remembered, and its
// documents are saved when files.autoSave says so on a change of window.
func (m *Workspaces) leave(t *WindowTab) {
	w := t.ws
	if w == nil {
		return
	}
	if n := w.keyNode; n != nil && n.HasFocus() && m.binding != nil {
		t.focus = m.binding.FocusManager().PrimaryFocus()
	}
	if s := w.shell; s != nil && s.Mounted() && s.autosave.ctl != nil {
		s.autosave.ctl.WindowFocusLost()
	}
}

// restoreFocus gives the keyboard focus back to what had it in a tab, once the frame that shows the tab is built (the
// tabs that are not shown are excluded from the focus, which takes it from them). A tab that never had the focus, or
// whose widget is gone, gives it to its active editor, when it has one.
func (m *Workspaces) restoreFocus(t *WindowTab) {
	if m.binding == nil {
		return
	}
	node := t.focus
	m.binding.RunPostFrame(func(time.Duration) {
		w := t.ws
		if m.ActiveTab() != t || w == nil {
			return
		}
		if node != nil && node.CanRequestFocus() && w.keyNode != nil && slices.Contains(node.Ancestors(), w.keyNode) {
			node.RequestFocus()
			return
		}
		if s := w.shell; s != nil && s.Mounted() {
			if e := s.activeEditor(); e != nil && e.focus != nil && w.keyNode != nil && !w.keyNode.HasFocus() {
				e.focus.Request()
			}
		}
	})
	m.binding.Scheduler().ScheduleFrame()
}

// pushTitle gives the window the title of the tab: the title of the workspace as the shell last made it.
func (m *Workspaces) pushTitle(t *WindowTab) {
	if t == nil || t.ws == nil {
		return
	}
	title := t.ws.title
	if e := t.ws.ext; e != nil {
		title = e.windowTitle() // the title of a tab of an extension is known without a shell
	}
	if title == "" {
		return
	}
	if c := t.ws.controller; c != nil {
		c.SetTitle(title)
	}
}

// refreshHost makes the widget that shows the tabs build again.
func (m *Workspaces) refreshHost() {
	if h := m.host; h != nil {
		h.refresh()
	}
}

// Move puts a tab at a place of the strip (clamped to the first and the last); the active tab stays the active one. It
// reports false for a tab that is not in the list.
func (m *Workspaces) Move(t *WindowTab, to int) bool {
	m.mu.Lock()
	from := slices.Index(m.tabs, t)
	if from < 0 {
		m.mu.Unlock()
		return false
	}
	to = max(0, min(to, len(m.tabs)-1))
	if to == from {
		m.mu.Unlock()
		return true
	}
	m.tabs = slices.Delete(m.tabs, from, from+1)
	m.tabs = slices.Insert(m.tabs, to, t)
	m.mu.Unlock()
	m.syncTabs()
	m.refreshHost()
	m.changed()
	return true
}

// ---- closing ----

// closeResult is how the questions of a workspace that closes were answered.
type closeResult struct {
	// proceed is false when the user cancelled, or a request was already being answered.
	proceed bool
	// discard says that the backups of the workspace are removed (the changes were saved or given up); false keeps
	// them for the next start.
	discard bool
}

// closeAsk asks a workspace the questions of closing it, and tells done the answer; it closes nothing. A workspace
// with no shell on screen has nothing to lose.
func (w *Workspace) closeAsk(reason CloseReason, done func(closeResult)) {
	// the question about the debug sessions comes last: what the user cancelled before it stopped nothing
	debugAsk := func(r closeResult) {
		w.confirmDebugOnClose(func(proceed bool) {
			if !proceed {
				done(closeResult{})
				return
			}
			done(r)
		})
	}
	if w.closer == nil {
		debugAsk(closeResult{proceed: true})
		return
	}
	w.closer(reason, func(r closeResult) {
		if !r.proceed {
			done(r)
			return
		}
		debugAsk(r)
	})
}

// commitClose does what ends a workspace once its questions are answered: the backups are removed or kept, the state
// is written and the marker of the running workspace is taken away.
func (w *Workspace) commitClose(discard bool) {
	if discard {
		w.discardBackups()
	} else if t := w.Backups(); t != nil {
		t.Pause() // the editors close with the workspace: their backups stay
	}
	if w.flushState != nil {
		w.flushState()
	}
	w.endBackups()
}

// RequestClose is the workspace being asked to close, by Close Workspace Tab or Quit (SPEC §10.10, §10.14). It never
// closes anything before the questions are answered: the caller keeps the tab open.
//
// A tab closes alone with CloseReasonTab (Workspaces.Close): when no document would lose changes, or files.hotExit
// leaves them to the backups (they are written first), it closes at once; else a dialog asks whether to save them.
// Save saves them (an untitled document through Save As) and closes; Don't Save closes; Cancel, or a save that fails
// or is cancelled, keeps the tab. The last tab leaves a No Folder tab.
//
// CloseReasonQuit is the quit of the whole application: every tab is asked in turn, in the order of the strip, and the
// application ends only when all agreed; Cancel anywhere keeps every tab. A request that comes while a dialog about
// closing is open is ignored.
func (w *Workspace) RequestClose(reason CloseReason) {
	m := w.Process.Workspaces
	if reason == CloseReasonQuit {
		m.RequestQuit(w)
		return
	}
	if t := m.tabOf(w); t != nil {
		m.Close(t, nil)
	}
}

// Close closes a tab after the questions about the unsaved changes of its documents (or the backups of hot exit,
// files.hotExit), disposes its workspace, and makes the tab that was active before it the active one. The last tab
// leaves a No Folder tab: Emetos never has no tab. done (it may be nil) is told, on the UI thread, whether the tab
// closed (false: the user cancelled, or a dialog or a quit was going on).
func (m *Workspaces) Close(t *WindowTab, done func(closed bool)) {
	if done == nil {
		done = func(bool) {}
	}
	if m.quitting || t == nil || t.gone || t.ws == nil {
		done(false)
		return
	}
	t.ws.closeAsk(CloseReasonTab, func(r closeResult) {
		if !r.proceed || t.gone {
			done(false)
			return
		}
		t.ws.commitClose(r.discard)
		m.removeTab(t)
		done(true)
	})
}

// RequestQuit quits the application: every tab is asked in turn, in the order of the strip, whether it may close (the
// questions about unsaved changes, or the backups of hot exit); when all agreed the workspaces write their state and
// the application ends. Cancel in any tab stops it and keeps all of them. A second request while the questions go on
// is ignored. from is the workspace that asked.
func (m *Workspaces) RequestQuit(from *Workspace) {
	if m.quitting {
		return
	}
	tabs := m.Tabs()
	if len(tabs) == 0 {
		m.exitApplication(from)
		return
	}
	m.quitting = true
	results := make([]closeResult, len(tabs))
	var step func(i int)
	step = func(i int) {
		if i == len(tabs) {
			for j, t := range tabs {
				if t.ws != nil {
					t.ws.commitClose(results[j].discard)
				}
			}
			m.exitApplication(from)
			return
		}
		t := tabs[i]
		if t.gone || t.ws == nil {
			step(i + 1)
			return
		}
		t.ws.closeAsk(CloseReasonQuit, func(r closeResult) {
			if !r.proceed {
				m.quitting = false
				return
			}
			results[i] = r
			step(i + 1)
		})
	}
	step(0)
}

// exitApplication ends the application: the Quit function of the workspace that asked, or of the manager, or of a
// workspace that has one, else the application is asked to exit without asking the observers again. The state is
// written first, and the launcher stops answering.
func (m *Workspaces) exitApplication(from *Workspace) {
	m.quitting = true
	m.syncTabs() // the state the tabs of extensions saved last
	if err := m.p.flushStates(context.WithoutCancel(m.ctxOr())); err != nil {
		m.p.Logger.Warn("the UI state cannot be written", "err", err)
	}
	if l := m.p.Launcher; l != nil {
		l.Close()
	}
	// a function that stands for the exit (a test's) leaves the application running: it may be asked again
	seam := func(f func()) {
		f()
		m.quitting = false
	}
	if from != nil && from.Quit != nil {
		seam(from.Quit)
		return
	}
	if m.Quit != nil {
		seam(m.Quit)
		return
	}
	for _, w := range m.All() {
		if w.Quit != nil {
			seam(w.Quit)
			return
		}
	}
	for _, w := range m.All() {
		if w.exit != nil {
			// the extensions end with the application on this way out too: the Git extension removes its socket and its folder (SPEC §10.30)
			m.closeRequirements()
			m.p.Extensions.Shutdown()
			w.exit()
			return
		}
	}
	// the extensions end with the application: their contexts are cancelled (SPEC §10.15), and so do the checks of their requirements
	m.closeRequirements()
	m.p.Extensions.Shutdown()
	if m.binding != nil {
		m.binding.ExitApplication(ui.AppExitTypeRequired)
	}
}

// removeTab takes a tab that closed out of the list and the window: its widgets are disposed with the next frame, and
// the tab leaves the list of the open tabs. A workspace without a folder is gone for good: its state is deleted. When
// it was the last tab a No Folder tab takes its place.
func (m *Workspaces) removeTab(t *WindowTab) {
	if t.gone {
		return
	}
	w := t.ws
	if w.Folder == "" {
		w.dropState = true
	}
	if m.Count() == 1 {
		// Emetos never has no tab: the new one is made first, so that the list is never empty
		if _, err := m.openFrom(WorkspaceSpec{}, w); err != nil {
			m.p.Logger.Warn("a workspace tab cannot be opened in place of the last one", "err", err)
		}
	}
	m.forget(t)
	m.syncTabs()
	if next := m.ActiveTab(); next != nil {
		m.pushTitle(next)
		m.restoreFocus(next)
	}
	m.refreshHost()
	m.changed()
	if sc := w.Extensions(); sc != nil && w.ext != nil {
		sc.WindowTabClosed() // the tab of an extension is closed for good; on quit the extension is not told
	}
	m.afterUnmount(func() {
		w.release()
		if w.dropState && w.stateID != "" {
			if err := w.stateStore().DeleteWindow(w.stateID); err != nil {
				m.p.Logger.Warn("the state of a closed workspace cannot be removed", "err", err)
			}
		}
	})
}

// forget takes a tab out of the lists and marks it gone.
func (m *Workspaces) forget(t *WindowTab) {
	m.mu.Lock()
	m.tabs = slices.DeleteFunc(m.tabs, func(x *WindowTab) bool { return x == t })
	m.order = slices.DeleteFunc(m.order, func(x *WindowTab) bool { return x == t })
	t.gone = true
	if t.ws != nil && t.ws.tab == t {
		t.ws.tab = nil
		t.ws.setManager(nil)
	}
	m.mu.Unlock()
}

// afterUnmount runs f after the frame that disposes the widgets of a workspace, or at once without a binding.
func (m *Workspaces) afterUnmount(f func()) {
	if m.binding == nil || m.host == nil {
		f()
		return
	}
	m.binding.RunPostFrame(func(time.Duration) { f() })
}

// release lets go of what a workspace that is gone holds: the tracker of its backups and its settings listeners.
func (w *Workspace) release() {
	w.stopExtensions()
	// the checks of the requirements end with the last workspace of the window (a test's workspace is often the only one, and
	// not a tab); a page shown later makes a new checker
	if m := w.Process.Workspaces; m != nil && m.reqs != nil && m.Count() <= 1 {
		m.closeRequirements()
	}
	b := &w.backups
	b.mu.Lock()
	tracker, stop := b.tracker, b.stopSettings
	b.tracker, b.stopSettings = nil, nil
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
	if tracker != nil {
		tracker.Dispose()
	}
	for _, stop := range w.stops {
		stop()
	}
	w.stops = nil
}

// ---- replacing the folder of a tab ----

// replaceWorkspace gives a tab another workspace, made for a folder (an empty path is none): the tab stays where it
// is and everything in it is made again, as at the start: the services of the old workspace are disposed and those of
// the new one created, and the state saved for the folder is restored. The caller closed the editors of the old
// workspace (and asked about their unsaved changes). The error is that of NewWorkspace.
func (m *Workspaces) replaceWorkspace(old *Workspace, folder, profile string) (*Workspace, error) {
	t := m.tabOf(old)
	if t == nil || !t.hosted || t.ws != old {
		return nil, errors.New("WorkspaceNotInATab", "the workspace is not shown in a tab of the window")
	}
	spec := WorkspaceSpec{Folder: folder, Profile: profile}
	if folder == "" && profile == "" {
		// Close Folder leaves the profile of the workspace as it is; a folder has the profile last used with it
		spec.Profile = old.ProfileName()
	}
	pw, err := m.prepare(m.ctxOr(), spec, old)
	if err != nil {
		return nil, err
	}
	next := pw.ws
	// the new workspace takes the place of the old one in the tab
	m.mu.Lock()
	old.tab = nil
	old.setManager(nil)
	next.tab = t
	next.setManager(m)
	t.ws = next
	m.mu.Unlock()
	t.page = m.pageOf(pw)
	t.focus = nil
	next.controller = old.controller
	m.followUserSettings(next)
	// what the old workspace leaves is removed once its widgets are gone: its backups were taken with its editors
	old.commitClose(true)
	m.syncTabs()
	m.pushTitle(t)
	m.refreshHost()
	m.afterUnmount(old.release)
	m.changed()
	return next, nil
}

// ---- opening a folder ----

// FolderPlacement is where a folder opens.
type FolderPlacement int

const (
	// PlaceFocus makes the tab that has the folder the active one.
	PlaceFocus FolderPlacement = iota
	// PlaceNewTab opens a new tab for the folder.
	PlaceNewTab
	// PlaceSameTab replaces the folder of the active tab (after the questions about unsaved changes).
	PlaceSameTab
)

// folderRequest is what the placement of a folder depends on.
type folderRequest struct {
	// Setting is window.openFoldersInNewWindow.
	Setting string
	// ForceNew and ForceReuse are --new-window and --reuse-window (the Ctrl key of Open Recent is ForceNew).
	ForceNew, ForceReuse bool
	// Open is true when a tab has the folder already, the tab that would be replaced included.
	Open bool
	// TargetEmpty is true when the tab that would be replaced has no folder and no editors.
	TargetEmpty bool
}

// placeFolder tells where a folder opens (SPEC §10.14). A folder that a tab has is never opened twice (the state id is
// made from the folder): that tab becomes the active one. --new-window (-n, and the Ctrl key of Open Recent) and
// --reuse-window (-r) decide next; then window.openFoldersInNewWindow, read as "in a new tab": "on" opens a new tab,
// "off" replaces the active tab, and "default" (and any other value) a new tab, unless the active tab is an untouched
// No Folder tab, which is replaced. A folder picked in the application (Open Folder, Open Recent, the button of the
// empty Explorer) and a folder given by a launch follow the same rule.
//
// Ported from VS Code: src/vs/platform/windows/electron-main/windowsMainService.ts (doOpenFolderOrWorkspace,
// shouldOpenNewWindow) and the setting window.openFoldersInNewWindow
func placeFolder(r folderRequest) FolderPlacement {
	switch {
	case r.Open:
		return PlaceFocus
	case r.ForceNew:
		return PlaceNewTab
	case r.ForceReuse:
		return PlaceSameTab
	}
	switch r.Setting {
	case "on":
		return PlaceNewTab
	case "off":
		return PlaceSameTab
	}
	if r.TargetEmpty {
		return PlaceSameTab
	}
	return PlaceNewTab
}

// placeFiles tells whether files that come with no folder open in a new No Folder tab (SPEC §10.14): --new-window
// does, --reuse-window does not, and window.openFilesInNewWindow decides otherwise: "on" opens a new tab, any other
// value (the default is "off") the active tab. (VS Code's "default" would open a new window for a launch; a tab is
// not worth that, so "default" is the active tab here.)
func placeFiles(setting string, forceNew, forceReuse bool) (newTab bool) {
	switch {
	case forceNew:
		return true
	case forceReuse:
		return false
	}
	return setting == "on"
}

// emptyWorkspace tells whether the workspace is an untouched No Folder tab: no folder, no document and no editor.
func (w *Workspace) emptyWorkspace() bool {
	if w.Folder != "" {
		return false
	}
	for _, d := range w.Documents.All() {
		if d != nil {
			return false
		}
	}
	if sh := w.shell; sh != nil && sh.group.grid != nil && len(editorgroup.AllTargets(sh.group.grid)) > 0 {
		return false
	}
	return true
}

// setting reads an application setting through the store of a workspace.
func (m *Workspaces) setting(w *Workspace, key string) string {
	if w == nil {
		return ""
	}
	return settings.Get[string](w.Settings, key, "")
}

// OpenFolder opens a folder as the request of workspace `from` (the one that asked; for a launch, the active one). An
// empty path closes the folder of the workspace. done is told on the UI thread, once the questions about unsaved
// changes are answered, whether the folder is open in a tab now (true also for a tab that had it already, which becomes
// the active one); it may be nil. The workspace that gets the folder is passed to done.
func (m *Workspaces) OpenFolder(from *Workspace, path string, forceNew, forceReuse bool, done func(w *Workspace)) {
	m.openFolderWith(from, path, forceNew, forceReuse, "", done)
}

// openFolderWith is OpenFolder for a workspace that opens with the profile of the name (see WorkspaceSpec.Profile);
// empty is the profile last used with the folder. A folder that is open already keeps the profile of its tab.
func (m *Workspaces) openFolderWith(from *Workspace, path string, forceNew, forceReuse bool, profile string, done func(w *Workspace)) {
	finish := func(w *Workspace) {
		if done != nil {
			done(w)
		}
	}
	if path != "" {
		path = filepath.Clean(path)
	}
	if path == "" {
		m.replaceFolder(from, "", "", finish)
		return
	}
	if from == nil {
		from = m.Active()
	}
	elsewhere := m.workspaceForFolder(path)
	req := folderRequest{
		Setting: m.setting(from, "window.openFoldersInNewWindow"), ForceNew: forceNew, ForceReuse: forceReuse,
		Open: elsewhere != nil, TargetEmpty: from != nil && from.emptyWorkspace(),
	}
	switch placeFolder(req) {
	case PlaceFocus:
		elsewhere.Raise()
		finish(elsewhere)
	case PlaceNewTab:
		w, err := m.openFrom(WorkspaceSpec{Folder: path, Profile: profile}, from)
		if err != nil {
			m.folderFailed(from, path, err)
			finish(nil)
			return
		}
		finish(w)
	default:
		m.replaceFolder(from, path, profile, finish)
	}
}

// folderFailed tells the user that a folder could not be opened.
func (m *Workspaces) folderFailed(from *Workspace, path string, err error) {
	m.p.Logger.Warn("cannot open the folder", "path", path, "err", err)
	if from == nil {
		from = m.Active()
	}
	if from != nil {
		from.Notify.Error("Emetos", "Cannot open the folder "+path+": "+describe(err))
	}
}

// replaceFolder makes a workspace open another folder after the questions about unsaved changes. A workspace the
// manager shows in a tab is made again (replaceWorkspace); a workspace on its own changes its folder in place
// (Workspace.SetFolder).
func (m *Workspaces) replaceFolder(w *Workspace, path, profile string, done func(*Workspace)) {
	if w == nil {
		done(nil)
		return
	}
	if sameFolder(w.Folder, path) || (path == "" && w.Folder == "") {
		if path != "" {
			w.Raise()
		}
		done(w)
		return
	}
	s := w.shell
	if s == nil || !s.Mounted() {
		done(nil)
		return
	}
	// the state of the folder that is left stays as it is while its editors close
	s.suspendState()
	s.closeAllEditors(func(closed bool) {
		if !closed {
			s.resumeState()
			done(nil)
			return
		}
		if w.managed() {
			next, err := m.replaceWorkspace(w, path, profile)
			if err != nil {
				m.folderFailed(w, path, err)
				s.resumeState()
				done(nil)
				return
			}
			done(next)
			return
		}
		if err := w.SetFolder(w.ctx, path); err != nil {
			m.folderFailed(w, path, err)
			s.resumeState()
			done(nil)
			return
		}
		if profile != "" {
			// a workspace on its own keeps its services: it moves to the profile in place
			if _, _, err := m.p.Profiles.Ensure(w.ctx, profile); err != nil {
				m.folderFailed(w, path, err)
			} else if err := w.SwitchProfile(w.ctx, profile); err != nil {
				m.p.Logger.Warn("cannot switch the profile", "profile", profile, "err", err)
			}
		}
		s.resumeState()
		done(w)
	})
}

// ---- launches ----

// HandleLaunch carries out a launch (the command line of another Emetos, SPEC §10.11) in the right tab, on the UI
// thread, by the rules of SPEC §10.14: the window is shown and brought to the front first (it may be hidden). A folder
// goes where placeFolder says (the tab that has it, the active tab with -r or the setting "off", a new tab with -n or
// the setting "on", and with "default" a new tab or an untouched No Folder tab replaced), under the --profile rules;
// the files, --goto, --diff and --merge that come with it open in the tab that got the folder. With no folder they
// open in the active tab, or in a new No Folder tab with -n or window.openFilesInNewWindow "on" (placeFiles); a launch
// with nothing else shows the window (and -n opens a No Folder tab). A --profile that the active tab does not use
// makes the files and the launch without a folder go to a new No Folder tab with the profile. done is told as
// Workspace.HandleLaunch's is; the returned function stops waiting.
func (m *Workspaces) HandleLaunch(args ipc.OpenArgs, done func(LaunchOutcome)) (cancel func()) {
	cancelled := false
	var inner func()
	cancel = func() {
		cancelled = true
		if inner != nil {
			inner()
		}
	}
	finish := func(o LaunchOutcome) { done(o) }
	deliver := func(w *Workspace, a ipc.OpenArgs) {
		if cancelled {
			return
		}
		w.whenReady(func() {
			if cancelled {
				return
			}
			inner = w.HandleLaunch(a, done)
		})
	}
	active := m.launchTarget()
	if active == nil && m.Active() != nil {
		// only tabs of extensions are open: a No Folder tab takes the launch
		w, err := m.openFrom(WorkspaceSpec{}, m.Active())
		if err != nil {
			m.p.Logger.Warn("cannot open a tab for the launch", "err", err)
			finish(LaunchOutcome{ExitCode: 1, Message: "cannot open a workspace tab: " + describe(err)})
			return cancel
		}
		active = w
	}
	if active == nil {
		finish(LaunchOutcome{ExitCode: 1, Message: "the window is not ready"})
		return cancel
	}
	// every launch shows the window (it may be hidden to the tray) and brings it to the front
	m.showWindow(active.controller)
	// --profile (SPEC §10.12): a tab of another profile is not changed; the launch opens a new tab with the profile,
	// unless --reuse-window says to use the tab as it is
	profile := args.Profile
	needsProfile := func(w *Workspace) bool { return profile != "" && !args.ReuseWindow && !m.usesProfile(w, profile) }
	// newTab opens a No Folder tab for the launch, or tells why it could not
	newTab := func() *Workspace {
		w, err := m.openFrom(WorkspaceSpec{Profile: profile}, active)
		if err != nil {
			m.p.Logger.Warn("cannot open a tab for the launch", "err", err)
			active.Notify.Error("Emetos", "Cannot open a new workspace tab: "+describe(err))
			return nil
		}
		return w
	}
	switch {
	case args.Tutor:
		// --tutor (SPEC §10.35): a fresh practice copy in a new tab, with the keys of the active tab
		m.openTutor(active, profile, finish)
	case args.Folder != "":
		forceNew := args.NewWindow || (needsProfile(active) && !active.emptyWorkspace())
		m.openFolderWith(active, args.Folder, forceNew, args.ReuseWindow, profile, func(w *Workspace) {
			if w == nil {
				// the user cancelled the questions of the tab that was replaced, or it failed: the files
				// still open in the tab that asked
				a := args
				a.Folder = ""
				deliver(active, a)
				return
			}
			w.Raise()
			a := args
			a.Folder = w.Folder
			deliver(w, a)
		})
	case len(args.Files) > 0 || len(args.Diff) > 0 || len(args.Merge) > 0:
		target := active
		inNewTab := args.NewWindow && !args.ReuseWindow
		if len(args.Files) > 0 && placeFiles(m.setting(active, "window.openFilesInNewWindow"), args.NewWindow, args.ReuseWindow) {
			inNewTab = true
		}
		if needsProfile(active) {
			inNewTab = true
		}
		if inNewTab {
			if w := newTab(); w != nil {
				target = w
			}
		}
		target.Raise()
		deliver(target, args)
	default:
		// no folder and no files: a new tab with --new-window or a profile the tab does not use, else the active
		// tab is shown
		target := active
		if (args.NewWindow && !args.ReuseWindow) || needsProfile(active) {
			if w := newTab(); w != nil {
				target = w
			}
		}
		target.Raise()
		deliver(target, args)
	}
	return cancel
}

// usesProfile tells whether a workspace uses the profile of a name (the profile need not exist: then it does not).
func (m *Workspaces) usesProfile(w *Workspace, name string) bool {
	profile, ok, err := m.p.Profiles.Lookup(m.ctxOr(), name)
	return err == nil && ok && profile == w.Profile()
}

// Raise makes the tab of the workspace the active one and shows the window and brings it to the front.
func (w *Workspace) Raise() {
	m := w.Process.Workspaces
	if m != nil {
		if t := m.tabOf(w); t != nil {
			m.Activate(t)
		}
		m.showWindow(w.controller)
		return
	}
	if c := w.controller; c != nil {
		c.Activate()
	}
}

// showWindow shows the window if the application hid it (the close button, the tray: hideWindow) and brings it to the
// front. c is the controller the caller knows (a workspace's); the controller of the implicit window is used when it has
// none. It is the one place that shows the window: a launch, Raise (the questions of a quit, the dialogs that need the
// user) and the tray's click and items call it, and it cancels a hide that has not finished. Glutter's Activate shows a
// hidden window too; SetHidden(false) before it keeps that explicit and covers a controller whose Activate does not.
func (m *Workspaces) showWindow(c widgets.WindowController) {
	m.tray.gen++
	m.tray.hidePending = false
	if c == nil {
		ic, ok := m.implicitController()
		if !ok {
			return
		}
		c = ic
	}
	if h, ok := c.(interface {
		IsHidden() bool
		SetHidden(bool)
	}); ok && h.IsHidden() {
		h.SetHidden(false)
	}
	c.Activate()
	// the tray says "Hide Emetos" again: it is built with the first frame of the shown window
	m.refreshTray()
}

// whenReady runs f once the shell of the workspace is on screen (at once when it is and nothing else waits, so the
// launches keep their order while markReady is still to run).
func (w *Workspace) whenReady(f func()) {
	if w.launcher != nil && len(w.onReady) == 0 {
		f()
		return
	}
	w.onReady = append(w.onReady, f)
}

// markReady runs what waited for the shell.
func (w *Workspace) markReady() {
	ready := w.onReady
	w.onReady = nil
	for _, f := range ready {
		f()
	}
}
