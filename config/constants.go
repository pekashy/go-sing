package config

import "go-sing/internal/layout"

// DeliveryConfigURL is empty in a build that uses the delivery config it was built with, delivery/delivery_config.json.
// A build can name one on a web server instead, which must be an https:// address:
// go build -ldflags "-X go-sing/config.DeliveryConfigURL=https://example.com/delivery.json"
var DeliveryConfigURL = ""

// DeliveryConfigURLEnv overrides DeliveryConfigURL at run time; the end-to-end tests use it.
const DeliveryConfigURLEnv = "GO_SING_DELIVERY_URL"

const (
	GoSingDataDir     = layout.DataDir
	SingBoxExeName    = layout.SingBoxExe
	appConfigFile     = "app_config.json"
	SingBoxConfigFile = "config.json"
	SingBoxLogFile    = layout.LogFile
	SingBoxLogDir     = layout.LogDir
)
