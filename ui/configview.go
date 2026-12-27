package ui

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

func (a *App) showSingBoxConfig() {
	defer a.updateButtonStates()

	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return
	}
	configData, err := os.ReadFile(configPath)
	if err != nil || string(configData) == a.configBuffer {
		return
	}
	a.configBuffer = string(configData)

	shown := a.configBuffer
	var formatted interface{}
	if err := json.Unmarshal(configData, &formatted); err == nil {
		prettyJSON, _ := json.MarshalIndent(formatted, "", "  ")
		shown = string(prettyJSON)
	}
	setLines(a.configText, strings.Split(shown, "\n"))
}

// watchConfigFile notices a config.json that something other than go-sing has
// put in place, changed or removed.
func (a *App) watchConfigFile() {
	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return
	}
	var size int64 = -1
	var modified time.Time
	for !a.closing.Load() {
		var nowSize int64 = -1
		var nowModified time.Time
		if info, err := os.Stat(configPath); err == nil {
			nowSize, nowModified = info.Size(), info.ModTime()
		}
		if nowSize != size || !nowModified.Equal(modified) {
			size, modified = nowSize, nowModified
			a.onUI(a.showSingBoxConfig)
		}
		time.Sleep(2 * time.Second)
	}
}

func (a *App) configExists() bool {
	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return false
	}

	_, err = os.Stat(configPath)
	return err == nil
}

func (a *App) handleCopyConfig() {
	if a.configBuffer == "" {
		return
	}

	a.window.Clipboard().SetContent(a.configBuffer)
}
