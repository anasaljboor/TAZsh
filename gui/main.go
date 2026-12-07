// Command tazsh-gui is the TAZsh desktop app (spec 008): a Wails v3 window around the Svelte frontend in
// frontend/. The frontend reaches the core only through the bridge in bind/, which calls app/.
package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/anasaljboor/tazsh/app"
	"github.com/anasaljboor/tazsh/gui/bind"
)

// The built frontend (make gui runs the Vite build first).
//
//go:embed all:frontend/dist
var assets embed.FS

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
	win := wa.Window.NewWithOptions(application.WebviewWindowOptions{Title: "TAZsh", Width: 1100, Height: 700, URL: "/"})
	// Closing the window ends its sessions (spec 008 part 3); the app then quits.
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { closeBridge() })
	if err := wa.Run(); err != nil {
		log.Fatal(err)
	}
}
