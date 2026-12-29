package main

import (
	_ "embed"
	"go-sing/config"
	"go-sing/internal/singleinstance"
	"go-sing/internal/supervisor"
	"go-sing/ui"
	"go-sing/vpn"
	"log"
	"os"

	"fyne.io/fyne/v2"
)

//go:embed Icon.png
var icon []byte

const olderRuns = "An older go-sing is still running, and the two cannot run at the same time.\n\n" +
	"Quit the older go-sing from its icon in the notification area: right-click the icon and choose Quit. " +
	"Then start go-sing again."

func main() {
	if len(os.Args) > 1 && os.Args[1] == supervisor.Command {
		os.Exit(supervisor.Main(os.Args[2:]))
	}

	if singleinstance.OlderRunning() {
		log.Println(olderRuns)
		singleinstance.Tell(olderRuns)
		os.Exit(1)
	}

	first, lock, err := singleinstance.Acquire()
	if err != nil {
		// Better two windows than none.
		log.Println("Could not check for another instance:", err)
	} else if !first {
		log.Println("Another instance is already running")
		os.Exit(0)
	}

	configFetcher := config.NewFetcher()

	app := ui.NewApp(configFetcher, fyne.NewStaticResource("Icon.png", icon))

	vpnController := vpn.NewController(app, configFetcher)

	app.SetVPNController(vpnController)

	app.Run(lock.Calls(), lock.Release)
}
