package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/chinadong/socknet/internal/app"
)

//go:embed all:frontend/dist
var assets embed.FS

// trayIcon is the ICO shown in the system notification area (Windows).
//
//go:embed build/windows/icon.ico
var trayIcon []byte

func main() {
	a, err := app.New(trayIcon)
	if err != nil {
		log.Fatalf("init app: %v", err)
	}

	err = wails.Run(&options.App{
		Title:     "SockNet",
		Width:     1040,
		Height:    700,
		MinWidth:  900,
		MinHeight: 560,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:     a.Startup,
		OnShutdown:    a.Shutdown,
		OnBeforeClose: a.BeforeClose,
		Bind: []interface{}{
			a,
		},
	})
	if err != nil {
		log.Fatalf("run: %v", err)
	}
}
