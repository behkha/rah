// Rah finds the best of a person's own configs for the network the computer is on, and keeps it connected.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"rah/engine"
)

//go:embed ui
var uiFiles embed.FS

//go:embed icons/app.png
var appIcon []byte

//go:embed icons/tray-on.png
var trayOn []byte

//go:embed icons/tray-off.png
var trayOff []byte

//go:embed icons/tray-on.ico
var trayOnIco []byte

//go:embed icons/tray-off.ico
var trayOffIco []byte

func main() {
	// Wails brings a mode along in which it exchanges any program for another, and variables switch it on. Rah has no use for it. The installer
	// runs Rah with an administrator's rights, and the person's variables are for every program of theirs to set.
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(strings.ToUpper(name), "WAILS_") {
			os.Unsetenv(name)
		}
	}
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "helper":
			err = engine.RunHelper(os.Args[2:])
		case "install-helper":
			err = engine.InstallHelper(os.Args[2:]...)
		case "remove-helper":
			err = engine.RemoveHelper()
		case "clean-up": // the uninstaller, after it ended the app by force
			err = engine.CleanUp(dataDir())
		case "serve":
			err = serve()
		case "version": // an older Rah asks a new one before it makes way for it, so this has to go on answering just that
			fmt.Println(engine.Version)
		case "operator": // whose an address is. build/test/drive.mjs asks the installed program
			fmt.Println(engine.Operator(strings.Join(os.Args[2:], " ")))
		default:
			err = window(slices.Contains(os.Args, "--hidden"))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := window(false); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func dataDir() string {
	if d := os.Getenv("RAH_DATA"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "Rah")
}

// importFile takes in configs.txt from the data folder, where the installer puts it, or from beside the program, as long
// as the app has no configs yet.
func importFile(ctx context.Context, a *engine.App) {
	places := []string{filepath.Join(dataDir(), "configs.txt")}
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		if i := strings.Index(dir, ".app/Contents/"); i > 0 {
			dir = filepath.Dir(dir[:i+4])
		}
		places = append(places, filepath.Join(dir, "configs.txt"))
	}
	for i, p := range places {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if a.Import(ctx, string(b)) && i == 0 {
			os.Remove(p) // it holds private keys; the copy in the app's own store is enough
		}
	}
}

// pages serves the window's files, the engine's state and the few things only the program itself can do. toUpdate says once that
// the window was opened for the update.
func pages(a *engine.App, extra func(cmd string, on bool, text string) error, login, toUpdate func() bool) http.Handler {
	files, _ := fs.Sub(uiFiles, "ui")
	m := http.NewServeMux()
	m.Handle("/", http.FileServerFS(files))
	m.Handle("/api/", a.Handler())
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(struct {
			engine.View
			Windows  bool `json:"windows"`
			Login    bool `json:"login"`
			ToUpdate bool `json:"toUpdate"`
		}{a.State(), runtime.GOOS == "windows", login(), toUpdate()})
	})
	for _, name := range []string{"window", "copy", "login", "releases"} {
		m.HandleFunc("POST /api/"+name, func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				Text string `json:"text"`
				On   bool   `json:"on"`
			}
			if r.Header.Get("X-Rah") != "1" || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q) != nil {
				http.Error(w, "no", http.StatusForbidden)
				return
			}
			out := map[string]string{}
			if err := extra(name, q.On, q.Text); err != nil {
				out["error"] = err.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(out)
		})
	}
	return m
}

// window runs the app. hidden starts it without showing the window, which is how it starts at login.
func window(hidden bool) error {
	a, err := engine.NewApp(dataDir())
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	var browserArgs []string
	if p, err := strconv.ParseUint(os.Getenv("RAH_DEBUG_PORT"), 10, 16); err == nil { // the automatic test looks in through this
		browserArgs = append(browserArgs, fmt.Sprintf("--remote-debugging-port=%d", p))
	}
	var app *application.App
	var win *application.WebviewWindow
	var atLogin, toUpdate atomic.Bool
	show := func() { win.Show(); win.Focus() }
	app = application.New(application.Options{
		Name: "Rah", Description: "Finds the best way out of the network you are on.", Icon: appIcon,
		Logger: slog.New(slog.DiscardHandler),
		Assets: application.AssetOptions{DisableLogging: true, Handler: pages(a, func(cmd string, on bool, text string) error {
			switch cmd {
			case "window":
				if text == "min" {
					win.Minimise()
				} else {
					win.Hide()
				}
			case "copy":
				app.Clipboard.SetText(text)
			case "login":
				var err error
				if on {
					err = app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: []string{"--hidden"}})
				} else {
					err = app.Autostart.Disable()
				}
				if err != nil {
					return err
				}
				atLogin.Store(on)
			case "releases":
				return app.Browser.OpenURL(engine.Releases)
			}
			return nil
		}, atLogin.Load, func() bool { return toUpdate.Swap(false) })},
		Mac:     application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true, WebviewUserDataPath: filepath.Join(dataDir(), "webview"), AdditionalBrowserArgs: browserArgs},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: "app.rah", OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
			if slices.Contains(d.Args, "--quit") {
				app.Quit()
			} else {
				show()
			}
		}},
		OnShutdown: func() { stop(); a.Wait(8 * time.Second) },
	})
	if slices.Contains(os.Args, "--quit") {
		return nil // for the installer: there was no running copy to pass this on to
	}
	full := application.ButtonEnabled
	if runtime.GOOS == "windows" {
		full = application.ButtonDisabled // or a double click on the bar and a pull to the top of the screen make the window fill it
	}
	win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Rah", Width: 400, Height: 620, DisableResize: true, URL: "/", Hidden: hidden,
		Frameless: runtime.GOOS == "windows", MaximiseButtonState: full,
		Mac:     application.MacWindow{TitleBar: application.MacTitleBarHiddenInset, InvisibleTitleBarHeight: 40},
		Windows: application.WindowsWindow{NonClientRegionSupport: true}, // the page's own bar moves the window: app-region in style.css
	})
	// Closing the window leaves the connection on. The icon in the menu bar or by the clock brings it back.
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		win.Hide()
		e.Cancel()
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { show() })

	tray := app.SystemTray.New()
	menu := app.NewMenu()
	status := menu.Add("").SetEnabled(false)
	toggle := menu.Add("Connect").OnClick(func(*application.Context) {
		if a.State().Want {
			a.Disconnect()
		} else {
			a.Connect()
		}
	})
	menu.AddSeparator()
	fresh := menu.Add("").OnClick(func(*application.Context) { toUpdate.Store(true); show() })
	menu.Add("Open Rah").OnClick(func(*application.Context) { show() })
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	if runtime.GOOS == "windows" {
		tray.OnClick(show) // the menu opens with the right button there
	}
	paint := func(v engine.View) {
		on := v.Phase == engine.On
		if runtime.GOOS == "darwin" {
			tray.SetTemplateIcon(map[bool][]byte{true: trayOn, false: trayOff}[on])
		} else {
			tray.SetIcon(map[bool][]byte{true: trayOnIco, false: trayOffIco}[on])
		}
		text := "Not connected"
		if name := ""; on {
			if v.Network != nil {
				name = " to " + v.Network.Name
			}
			text = "Connected" + name
		} else if v.Phase == engine.Connecting {
			text = "Connecting"
		} else if v.Phase == engine.NoLine || v.Phase == engine.LocalOnly {
			text = "No internet"
		}
		status.SetLabel(text)
		toggle.SetLabel(map[bool]string{true: "Disconnect", false: "Connect"}[v.Want])
		if fresh.SetHidden(v.Update == nil); v.Update != nil {
			fresh.SetLabel("Update to " + v.Update.Version)
		}
		menu.Update()
		tray.SetTooltip("Rah: " + strings.ToLower(text[:1]) + text[1:])
	}
	a.Replaced = func() {
		if runtime.GOOS == "darwin" { // on Windows the installer ends it
			app.Quit()
		}
	}
	changed := make(chan struct{}, 1)
	a.Changed = func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	paint(a.State())
	go func() {
		last := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			v := a.State()
			key := fmt.Sprint(v.Phase, v.Want)
			if v.Network != nil {
				key += v.Network.Name
			}
			if v.Update != nil {
				key += " " + v.Update.Version
			}
			if key != last {
				last = key
				application.InvokeSync(func() { paint(v) })
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		// The installer leaves this mark once: from the first start on, the app starts with the computer.
		if mark := filepath.Join(dataDir(), "first-run"); os.Remove(mark) == nil {
			app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: []string{"--hidden"}})
		}
		if on, err := app.Autostart.IsEnabled(); err == nil {
			atLogin.Store(on)
		}
		go func() {
			importFile(ctx, a)
			a.Run(ctx, true)
		}()
	})
	return app.Run()
}

// serve shows the same pages in an ordinary browser, for development. Only on this computer.
func serve() error {
	engine.Rehearsal = true
	a, err := engine.NewApp(dataDir())
	if err != nil {
		return err
	}
	a.Replaced = func() { os.Exit(0) }
	go func() {
		importFile(context.Background(), a)
		a.Run(context.Background(), false)
	}()
	port := os.Getenv("RAH_PORT") // a second one beside the first
	if port == "" {
		port = "8872"
	}
	addr := "127.0.0.1:" + port
	fmt.Println("http://" + addr)
	no := func() bool { return false }
	h := pages(a, func(string, bool, string) error { return nil }, no, no)
	return http.ListenAndServe(addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr && r.Host != "localhost:"+port { // a web page elsewhere that points its own name here
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	}))
}
