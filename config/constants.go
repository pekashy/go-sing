package config

// DeliveryConfigURL is a variable so that a build can set it without editing the source:
// go build -ldflags "-X go-sing/config.DeliveryConfigURL=https://example.com/delivery.json"
var DeliveryConfigURL = "https://raw.githubusercontent.com/pekashy/go-sing/a311c5534eeda63ab8c7c82ecbec5861ff1e2538/delivery/delivery_config.json"

// DeliveryConfigURLEnv overrides DeliveryConfigURL at run time; the end-to-end tests use it.
const DeliveryConfigURLEnv = "GO_SING_DELIVERY_URL"

const (
	GoSingDataDir     = "go-sing-data"
	SingBoxExeName    = "sing-box.exe"
	appConfigFile     = "app_config.json"
	SingBoxConfigFile = "config.json"
	SingBoxLogFile    = "sing-box.log"
	SingBoxLogDir     = "logs"
)
