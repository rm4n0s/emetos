package extensions

import (
	"github.com/rm4n0s/emetos/extension"
	"github.com/rm4n0s/emetos/extensions/containers"
	"github.com/rm4n0s/emetos/extensions/cpp"
	"github.com/rm4n0s/emetos/extensions/csharp"
	"github.com/rm4n0s/emetos/extensions/css"
	"github.com/rm4n0s/emetos/extensions/diff"
	"github.com/rm4n0s/emetos/extensions/docker"
	"github.com/rm4n0s/emetos/extensions/epub"
	"github.com/rm4n0s/emetos/extensions/git"
	"github.com/rm4n0s/emetos/extensions/gitscm"
	"github.com/rm4n0s/emetos/extensions/golang"
	"github.com/rm4n0s/emetos/extensions/gomod"
	"github.com/rm4n0s/emetos/extensions/hosting"
	"github.com/rm4n0s/emetos/extensions/html"
	"github.com/rm4n0s/emetos/extensions/httpclient"
	"github.com/rm4n0s/emetos/extensions/ini"
	"github.com/rm4n0s/emetos/extensions/internal/dbconn"
	"github.com/rm4n0s/emetos/extensions/internal/keyqr"
	"github.com/rm4n0s/emetos/extensions/java"
	"github.com/rm4n0s/emetos/extensions/javascript"
	"github.com/rm4n0s/emetos/extensions/json"
	"github.com/rm4n0s/emetos/extensions/less"
	"github.com/rm4n0s/emetos/extensions/makefile"
	"github.com/rm4n0s/emetos/extensions/markdown"
	"github.com/rm4n0s/emetos/extensions/mediapreview"
	"github.com/rm4n0s/emetos/extensions/mongodb"
	"github.com/rm4n0s/emetos/extensions/pdf"
	"github.com/rm4n0s/emetos/extensions/podman"
	"github.com/rm4n0s/emetos/extensions/python"
	"github.com/rm4n0s/emetos/extensions/redis"
	"github.com/rm4n0s/emetos/extensions/references"
	"github.com/rm4n0s/emetos/extensions/remotework"
	"github.com/rm4n0s/emetos/extensions/rust"
	"github.com/rm4n0s/emetos/extensions/scss"
	"github.com/rm4n0s/emetos/extensions/search"
	"github.com/rm4n0s/emetos/extensions/shellscript"
	"github.com/rm4n0s/emetos/extensions/sql"
	"github.com/rm4n0s/emetos/extensions/tasks"
	"github.com/rm4n0s/emetos/extensions/terminal"
	"github.com/rm4n0s/emetos/extensions/typescript"
	"github.com/rm4n0s/emetos/extensions/varemara"
	"github.com/rm4n0s/emetos/extensions/xml"
	"github.com/rm4n0s/emetos/extensions/yaml"
)

// All returns the constructors of the extensions compiled into Emetos, in activation order. It makes a new slice at each
// call, so nobody can change the list; there is no registration from init functions. To add an extension, add its folder
// and one line here.
//
// The language packs come first, in the order the languages are registered (SPEC §8.1, D13: Go, Markdown, JSON, YAML,
// Python, JavaScript and TypeScript, then the rest): the order of the list is the order of registration, which decides
// which language wins when two claim the same file name. internal/core/language/packfs lists the same packs in the same
// order for the tests, and a test in cmd/emetos keeps the two the same. Varemara (extensions/varemara, D56) follows C#. The test extension of the contract is
// extensions/internal/testext; it is never in the list. The extensions of the workbench follow the packs: the Tasks tab of
// the panel (extensions/tasks) and the Terminal tab of the panel (extensions/terminal), then Remote Work (extensions/remotework, whose instances share
// one hub made here, with the Source of the real cameras, which opens no device before the Scan QR Code dialog does), then the Sharing status item
// (extensions/hosting, step 17e.4), which reads how the hub of Remote Work hosts the workspace, and the extension "Databases" (extensions/internal/dbconn, step 19.1), the
// connections and their view that the SQL, MongoDB and Redis extensions of M19 to M21 share: they register their engines in the one
// hub made here, which reads nothing (not even the connection file) until a view of it is shown. The SQL extension (extensions/sql, step
// 19.2) is a language pack in the list of the packs and the driver of its engines in that hub: its instances share one sql.Hub made here. The MongoDB
// (extensions/mongodb, step 20.1) is listed with the language packs, after them, because it contributes a language, the
// playgrounds (.mongodb), and the order of the languages is the order of registration; it registers its engine in the same hub.
// Redis (extensions/redis, step 21.1) follows the hub, and adds its engine to it when the view is shown.
// The HTTP Client (extensions/httpclient, step 27.3) follows Redis: it adds a view container with its Collections, Environments and History
// views, the item of the status bar that names the active environment, and the environment editor tab; it reads the files of
// .emetos/http in the background and asks the keyring for nothing until a secret is read or written.
//
// The Containers view of Docker (extensions/containers, step 18.2) follows the Search view: it adds a view container to the side bar, a
// tab to the panel (the logs) and two kinds of editor tab, and starts nothing until a view of it is shown. The Podman extension
// (extensions/podman, step 18.4) follows it and does the same for Podman.
//
// Media Preview (extensions/mediapreview, step 36.2) follows the HTTP Client: the file editor of images (SPEC §10.37); it reads nothing until an
// image is opened. The PDF Viewer (extensions/pdf, step 36.5) follows it, and runs Poppler only when a PDF is opened; the EPUB Reader
// (extensions/epub, step 36.8) follows that, and reads a book only when one is opened.
//
// Git (extensions/gitscm, step 24.5) follows them: it provides the Source Control view with the repositories of the folder, and starts
// at once, but runs git in a repository only after the user trusted it.
//
// The References view (extensions/references) is last: it adds a view to the side bar and asks the language servers the packs start.
func All() []extension.Factory {
	rw := remotework.NewHub(remotework.HubOptions{Camera: keyqr.NewV4L2()})
	db := dbconn.NewHub(dbconn.HubOptions{})
	sqlHub := sql.NewHub(db)
	return []extension.Factory{
		golang.New, json.New, yaml.New, markdown.New, python.New, javascript.New, typescript.New,
		html.New, css.New, scss.New, less.New, xml.New, sql.FactoryOf(sqlHub), shellscript.New, makefile.New, docker.New, ini.New,
		cpp.New, rust.New, diff.New, git.New, gomod.New, java.New, csharp.New, varemara.New, mongodb.FactoryOf(db),
		search.New, containers.New, podman.New,
		tasks.New, terminal.New, remotework.FactoryOf(rw),
		hosting.NewFactory(rw.Hosting()),
		dbconn.Factory(db), redis.Factory(db), httpclient.New, mediapreview.New, pdf.New, epub.New,
		gitscm.New, references.New,
	}
}
