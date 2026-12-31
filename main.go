package main

import (
	_ "embed"
	"fmt"
	"go-sing/config"
	"go-sing/internal/setup"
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
	"It runs from %s. Quit it from its icon in the notification area: right-click the icon and choose Quit. " +
	"Then start go-sing again."

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case supervisor.Command:
			os.Exit(supervisor.Main(os.Args[2:]))
		case setup.Command:
			// go-sing's installer and uninstaller run these.
			os.Exit(setup.Main(os.Args[2:]))
		}
	}

	if program, running := singleinstance.OlderRunning(); running {
		text := fmt.Sprintf(olderRuns, program)
		log.Println(text)
		singleinstance.Tell(text)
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
