package config

import "testing"

func TestCheckSingBoxConfig(t *testing.T) {
	accepted := map[string]string{
		"a plain config":             `{"log": {"level": "info"}, "outbounds": [{"type": "direct"}]}`,
		"one section is enough":      `{"inbounds": []}`,
		"line comments":              "{\n  // the log\n  \"log\": {}, # and more\n  \"route\": {}\n}",
		"block comments":             `{"log": /* quiet */ {"disabled": true}}`,
		"trailing commas":            `{"inbounds": [{"type": "tun",},], "outbounds": [],}`,
		"a byte order mark":          "\xef\xbb\xbf" + `{"dns": {}}`, // which go-sing takes off before it saves the config
		"comment marks in strings":   `{"outbounds": [{"server": "https://example.com/a#b", "note": "/* not a comment */"}]}`,
		"an escaped quote in a text": `{"log": {"output": "C:\\logs\\\"box\".log"}, "route": {}}`,
	}
	for name, config := range accepted {
		if err := checkSingBoxConfig([]byte(config)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}

	refused := map[string]string{
		"a web page":                   "<html><body>Sign in to this Wi-Fi network</body></html>",
		"an empty answer":              "",
		"a config cut off":             `{"log": {"level": "info"}, "inbounds": [`,
		"null":                         "null",
		"a list":                       `[{"log": {}}]`,
		"another service's JSON":       `{"error": "subscription expired"}`,
		"an empty object":              `{}`,
		"an unfinished block comment":  `{"log": {}} /* and then`,
		"a comment in place of a text": `{"log": // {} }`,
	}
	for name, answer := range refused {
		if err := checkSingBoxConfig([]byte(answer)); err == nil {
			t.Errorf("%s: accepted as a sing-box config", name)
		}
	}
}
