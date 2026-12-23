package main

import (
	"embed"

	"dkst/room/internal/server"
)

//go:embed web admin
var assets embed.FS

//go:embed build/tray.png
var trayIcon []byte

//go:embed build/tray-dark.png
var darkTrayIcon []byte

func main() {
	server.Run(assets, trayIcon, darkTrayIcon)
}
