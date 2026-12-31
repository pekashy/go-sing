// Package supervisor runs sing-box from a second, elevated copy of go-sing
// ("go-sing.exe supervise ..."), so that go-sing itself needs no administrator rights.
package supervisor

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"
)

const Command = "supervise"

// The two copies talk over a loopback TCP connection, one message a line: a word, a space, the rest.
const (
	MsgHello   = "hello"   // supervisor to go-sing: the token it was started with
	MsgWelcome = "welcome" // go-sing to supervisor: start sing-box; an installed go-sing adds its Handover
	MsgStarted = "started" // sing-box's process id
	MsgLog     = "log"     // one line of sing-box's output
	MsgExited  = "exited"  // sing-box's exit code
	MsgError   = "error"   // why sing-box could not be started
	// MsgRestarting says that sing-box ended before it was up and is started again after a pause.
	MsgRestarting = "restarting"
	MsgStop       = "stop" // go-sing to supervisor

	// EventLost ends a session whose supervisor went away without saying how sing-box ended.
	EventLost = "lost"
)

type Event struct {
	Kind string
	Text string
}

// Handover is what an installed go-sing gives to the process that runs sing-box. That process has administrator
// rights, and reads nothing from a folder that a program without them can write to: the config comes over the
// connection, and goes into a folder of the administrators.
type Handover struct {
	// User is the user of go-sing's window, as Windows names users. Sing-box's log is theirs to read.
	User string
	// Config is the config that sing-box runs with.
	Config []byte
}

// maxWelcome bounds the line that carries a Handover: the largest config that go-sing fetches, as base64.
const maxWelcome = 24 << 20

func (h *Handover) encode() string {
	if h == nil {
		return ""
	}
	return h.User + " " + base64.StdEncoding.EncodeToString(h.Config)
}

func decodeHandover(payload string) (*Handover, error) {
	user, encoded, found := strings.Cut(payload, " ")
	if !found || user == "" || encoded == "" {
		return nil, errors.New("go-sing's window sent no config for sing-box")
	}
	config, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("the config that go-sing's window sent cannot be read: " + err.Error())
	}
	return &Handover{User: user, Config: config}, nil
}

func Encode(kind, payload string) string {
	if payload == "" {
		return kind + "\n"
	}
	return kind + " " + payload + "\n"
}

func Decode(line string) (kind, payload string) {
	line = strings.TrimRight(line, "\r\n")
	kind, payload, _ = strings.Cut(line, " ")
	return kind, payload
}

// CleanLine takes out the terminal colour codes, which sing-box prints even
// when no terminal is there, and other characters that a text widget cannot show.
func CleanLine(line string) string {
	if !utf8.ValidString(line) {
		line = strings.ToValidUTF8(line, "?")
	}
	var clean strings.Builder
	clean.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			i = skipEscape(line, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		i += size
		switch {
		case r == '\t':
			clean.WriteString("    ")
		case r < 0x20 || (r >= 0x7f && r < 0xa0):
			clean.WriteByte(' ')
		default:
			clean.WriteRune(r)
		}
	}
	return strings.TrimRight(clean.String(), " ")
}

func skipEscape(line string, at int) int {
	i := at + 1
	if i >= len(line) || line[i] != '[' {
		return i
	}
	for i++; i < len(line); i++ {
		if line[i] >= 0x40 && line[i] <= 0x7e {
			return i + 1
		}
	}
	return i
}
