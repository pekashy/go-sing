//go:build windows

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

func (s *scenario) release(version string, exe []byte) Delivery {
	inArchive := "sing-box-" + version + "-windows-amd64/" + singBoxExe
	archive := "/release/sing-box-" + version + ".zip"
	// makeZip makes the same bytes of the same file each time, so a test that serves the archive in its own way
	// matches this checksum.
	zipped := makeZip(inArchive, exe)
	sum := sha256.Sum256(zipped)
	s.content.Handle(archive, serveBytes(zipped, "application/zip"))
	s.content.Handle("/license", serveBytes([]byte("the sing-box licence, as served to the tests\n"), "text/plain"))
	return Delivery{
		DefaultSubscriptionURL: s.content.URL + "/sub/default",
		SingBoxLicenseFile:     s.content.URL + "/license",
		SingBoxZipURL:          s.content.URL + archive,
		SingBoxZipSHA256:       hex.EncodeToString(sum[:]),
		SingBoxVersion:         version,
		InArchiveExecPath:      inArchive,
	}
}

func (s *scenario) archivePath(version string) string {
	return "/release/sing-box-" + version + ".zip"
}

func (s *scenario) serveSubscription(name, body string) string {
	s.content.Handle("/sub/"+name, serveBytes([]byte(body), "application/json"))
	return s.content.URL + "/sub/" + name
}

type appConfig struct {
	SubscriptionURL       string `json:"subscription_url"`
	CurrentSingBoxVersion string `json:"current_sing_box_version"`
}

func (s *scenario) writeData(name string, content []byte) {
	s.t.Helper()
	path := filepath.Join(s.dataDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *scenario) readData(name string) string {
	data, _ := os.ReadFile(filepath.Join(s.dataDir, name))
	return string(data)
}

func (s *scenario) savedAppConfig() appConfig {
	var saved appConfig
	json.Unmarshal([]byte(s.readData("app_config.json")), &saved)
	return saved
}

// install puts go-sing's folder in the state an earlier session would have left.
func (s *scenario) install(exe []byte, version, subscriptionURL, config string) {
	s.writeData(singBoxExe, exe)
	saved, _ := json.MarshalIndent(appConfig{SubscriptionURL: subscriptionURL, CurrentSingBoxVersion: version}, "", "  ")
	s.writeData("app_config.json", saved)
	if config != "" {
		s.writeData("config.json", []byte(config))
	}
}

const installedVersion = "1.0.0-e2e"

// installed is the common starting point: sing-box is in place (here: the stand-in
// whose behaviour the config scripts), the subscription is saved and reachable.
func (s *scenario) installed(config string) *App {
	s.t.Helper()
	return s.installedWith(fakebox, config)
}

func (s *scenario) installedWith(exe []byte, config string) *App {
	s.t.Helper()
	s.content.ServeJSON("/delivery", s.release(installedVersion, exe))
	subscription := s.serveSubscription("main", config)
	s.install(exe, installedVersion, subscription, config)
	app := s.launch()
	app.waitForStart("Start", true)
	return app
}

// fakeConfig scripts the stand-in sing-box; its log section is what makes it pass for a sing-box config.
func fakeConfig(marker string, script map[string]any) string {
	document := map[string]any{"marker": marker, "log": map[string]any{"level": "info"}}
	if script != nil {
		document["fakebox"] = script
	}
	body, _ := json.MarshalIndent(document, "", "  ")
	return string(body)
}

func fakeVariant(tag string) []byte {
	return append(append([]byte(nil), fakebox...), []byte("\nvariant:"+tag+"\n")...)
}
