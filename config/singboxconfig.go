package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

var errNotAConfig = errors.New("the server's answer is not a sing-box config")

var configSections = []string{"log", "dns", "ntp", "certificate", "endpoints", "inbounds", "outbounds", "route", "services", "experimental"}

// checkSingBoxConfig tells a config from what a broken server or a Wi-Fi login
// page sends in its place.
func checkSingBoxConfig(data []byte) error {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(asStrictJSON(data), &document); err != nil {
		return fmt.Errorf("%w: %v", errNotAConfig, err)
	}
	for _, section := range configSections {
		if _, present := document[section]; present {
			return nil
		}
	}
	return fmt.Errorf("%w: it has none of a config's sections", errNotAConfig)
}

// byteOrderMark is what Windows' editors put before a file saved as "UTF-8 with BOM". sing-box's config reader
// refuses a file that begins with it, so go-sing saves a config without it.
var byteOrderMark = []byte("\xef\xbb\xbf")

// asStrictJSON drops what sing-box's config reader accepts beyond JSON, comments and a comma before a closing
// bracket, and the byte order mark that go-sing removes before it saves a config.
func asStrictJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, byteOrderMark)
	strict := make([]byte, 0, len(data))
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case inString:
			strict = append(strict, c)
			if c == '\\' && i+1 < len(data) {
				i++
				strict = append(strict, data[i])
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			strict = append(strict, c)
		case c == '#', c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return append(strict, data[i:]...)
			}
			i += end + 3
			strict = append(strict, ' ')
		case c == '}' || c == ']':
			last := len(bytes.TrimRight(strict, " \t\r\n")) - 1
			if last >= 0 && strict[last] == ',' {
				strict[last] = ' '
			}
			strict = append(strict, c)
		default:
			strict = append(strict, c)
		}
	}
	return strict
}
