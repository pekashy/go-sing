package config

import (
	"slices"
	"testing"
)

func TestCheckSingBoxConfig(t *testing.T) {
	accepted := map[string]string{
		"a plain config":             `{"log": {"level": "info"}, "outbounds": [{"type": "direct"}]}`,
		"one section is enough":      `{"inbounds": []}`,
		"line comments":              "{\n  // the log\n  \"log\": {}, # and more\n  \"route\": {}\n}",
		"block comments":             `{"log": /* quiet */ {"disabled": true}}`,
		"trailing commas":            `{"inbounds": [{"type": "tun",},], "outbounds": [],}`,
		"a byte order mark":          "\xef\xbb\xbf" + `{"dns": {}}`,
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

func TestTunDevices(t *testing.T) {
	cases := map[string]struct {
		config string
		want   []string
	}{
		"a config shaped like the users'":        {`{"inbounds": [{"type": "tun", "tag": "tun-in", "interface_name": "gosing1", "stack": "gvisor"}]}`, []string{"gosing1"}},
		"comments and trailing commas":           {"{\n  // the tunnel\n  \"inbounds\": [{\"type\": \"tun\", \"interface_name\": \"wg9\",},],\n}", []string{"wg9"}},
		"two TUN inbounds among others":          {`{"inbounds": [{"type": "tun", "interface_name": "a"}, {"type": "mixed", "listen_port": 1080}, {"type": "tun", "interface_name": "b"}]}`, []string{"a", "b"}},
		"a TUN that leaves its name to sing-box": {`{"inbounds": [{"type": "tun"}]}`, nil},
		"no TUN inbound":                         {`{"inbounds": [{"type": "socks", "listen_port": 1080}]}`, nil},
		"no inbounds":                            {`{"log": {}}`, nil},
		"not a config":                           {"<html></html>", nil},
	}
	for name, test := range cases {
		if got := TunDevices([]byte(test.config)); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}
