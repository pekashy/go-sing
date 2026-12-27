// Package supervisor runs sing-box from a second, elevated copy of go-sing
// ("go-sing.exe supervise ..."), so that go-sing itself needs no administrator rights.
package supervisor

import (
	"strings"
	"unicode/utf8"
)

// Command is the first command-line argument that makes go-sing act as the supervisor.
const Command = "supervise"

// The two copies talk over a loopback TCP connection, one message a line: a word, a space, the rest.
const (
	MsgHello   = "hello"   // supervisor to go-sing: the token it was started with
	MsgWelcome = "welcome" // go-sing to supervisor: start sing-box
	MsgStarted = "started" // sing-box's process id
	MsgLog     = "log"     // one line of sing-box's output
	MsgExited  = "exited"  // sing-box's exit code
	MsgError   = "error"   // why sing-box could not be started
	MsgStop    = "stop"    // go-sing to supervisor

	// EventLost ends a session whose supervisor went away without saying how sing-box ended.
	EventLost = "lost"
)

// Event is a message of the supervisor: Kind is one of the Msg constants, or EventLost.
type Event struct {
	Kind string
	Text string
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

// skipEscape returns the index after the escape sequence that starts at line[at].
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
