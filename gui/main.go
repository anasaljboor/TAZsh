// Command tazsh-gui is the TAZsh desktop app (spec 008): a Wails v3 window around the Svelte frontend in
// frontend/, which reaches the core only through app/ (the bridge comes in spec 008 part 3).
package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The built frontend (make gui runs the Vite build first).
//
//go:embed all:frontend/dist
var assets embed.FS

func main() {
	a := application.New(application.Options{
		Name:   "TAZsh",
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	a.Window.NewWithOptions(application.WebviewWindowOptions{Title: "TAZsh", Width: 1100, Height: 700, URL: "/"})
	if err := a.Run(); err != nil {
		log.Fatal(err)
	}
}
