package supervisor

import "testing"

func TestCleanLine(t *testing.T) {
	cases := map[string]string{
		"plain text":                             "plain text",
		"\x1b[36mINFO\x1b[0m[0000] started":      "INFO[0000] started",
		"\x1b[1;31mFATAL\x1b[0m bad":             "FATAL bad",
		"tab\there":                              "tab    here",
		"bell\x07and\x00null":                    "bell and null",
		"trailing spaces   ":                     "trailing spaces",
		"Привет, мир":                            "Привет, мир",
		"broken \xff utf8":                       "broken ? utf8",
		"escape at the end \x1b":                 "escape at the end",
		"unfinished sequence \x1b[12":            "unfinished sequence",
		"c1 control \u0085 here":                 "c1 control   here",
		"\x1b[38;5;196mred\x1b[0m and \x1b[Kend": "red and end",
	}
	for input, want := range cases {
		if got := CleanLine(input); got != want {
			t.Errorf("CleanLine(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestEncodeAndDecode(t *testing.T) {
	cases := []struct{ kind, payload string }{
		{MsgHello, "0123abcd"},
		{MsgStop, ""},
		{MsgLog, "INFO[0000] a line with  spaces "},
		{MsgExited, "0"},
	}
	for _, c := range cases {
		kind, payload := Decode(Encode(c.kind, c.payload))
		if kind != c.kind || payload != c.payload {
			t.Errorf("Decode(Encode(%q, %q)) = %q, %q", c.kind, c.payload, kind, payload)
		}
	}
	if kind, payload := Decode("exited 3\r\n"); kind != MsgExited || payload != "3" {
		t.Errorf(`Decode("exited 3\r\n") = %q, %q`, kind, payload)
	}
}
