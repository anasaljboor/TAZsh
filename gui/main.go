// Command tazsh-gui is the TAZsh desktop app (spec 008): a Wails v3 window around the Svelte frontend in
// frontend/. The frontend reaches the core only through the bridge in bind/, which calls app/.
package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/anasaljboor/tazsh/app"
	"github.com/anasaljboor/tazsh/gui/bind"
)

// The built frontend (make gui runs the Vite build first).
//
//go:embed all:frontend/dist
var assets embed.FS

// menu is the application menu, which macOS shows (the other platforms show none): Wails' default
// without File, View and Help. Their Close Window takes ⌘W, the session's key, and would end every
// session; Reload (⌘R) would make the frontend forget the sessions it opened; Help loads a remote site.
func menu() *application.Menu {
	m := application.NewMenu()
	m.AddRole(application.AppMenu) // macOS only; nil elsewhere
	m.AddRole(application.EditMenu)
	if runtime.GOOS == "darwin" { // elsewhere Wails' Window menu has Close Window on Ctrl+W, the shell's delete-word
		m.AddRole(application.WindowMenu)
	}
	return m
}

// homeProblem says what is wrong with the home folder, or nil. Without a usable one the WebView loads
// nothing and the window stays blank (seen on macOS with HOME pointing at a deleted folder).
func homeProblem(dir string) error {
	if dir == "" {
		return errors.New("your home folder is not set (HOME is empty)")
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("your home folder %s does not exist", dir)
	case err != nil:
		return fmt.Errorf("your home folder %s cannot be used: %w", dir, err)
	case !fi.IsDir():
		return fmt.Errorf("your home folder %s is not a folder", dir)
	}
	return nil
}

func main() {
	core, err := app.New(app.Options{Paths: app.OSPaths{}, DefaultUser: app.OSPaths{}.User(), AgentSocket: app.OSPaths{}.AgentSocket()})
	if err != nil {
		log.Fatal(err)
	}
	var wa *application.App
	// Prompts are PromptAsk events, answered through Respond: no in-process Prompter.
	bridge, closeBridge := bind.New(core, func(event []byte) { wa.Event.Emit(bind.Event, event) })
	wa = application.New(application.Options{
		Name:     "TAZsh",
		Services: []application.Service{application.NewService(bridge)},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:      application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		OnShutdown: func() {
			closeBridge()
			if err := core.Close(); err != nil {
				log.Print(err)
			}
		},
	})
	wa.Menu.Set(menu())
	home, _ := os.UserHomeDir() // "" when unset: homeProblem says so
	if err := homeProblem(home); err != nil {
		// No window: it would stay blank. Say why, then quit.
		wa.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
			d := wa.Dialog.Error().SetTitle("TAZsh cannot start").
				SetMessage(fmt.Sprintf("%s.\n\nSet HOME to your home folder, then open TAZsh again.", err))
			d.AddButton("Quit").SetAsDefault().OnClick(wa.Quit)
			d.Show()
		})
		if err := wa.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	win := wa.Window.NewWithOptions(application.WebviewWindowOptions{Title: "TAZsh", Width: 1100, Height: 700, URL: "/"})
	// Closing the window ends its sessions (spec 008 part 3); the app then quits.
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { closeBridge() })
	if err := wa.Run(); err != nil {
		log.Fatal(err)
	}
}
