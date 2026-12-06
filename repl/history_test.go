//go:build !repl.nohistory

package repl

import (
	"bytes"
	"testing"
)

func TestHistory(t *testing.T) {
	var in bytes.Buffer
	var want []string
	for i := range 10 {
		cmd := "command-entry-" + string(rune('0'+i))
		in.WriteString(cmd + "\r")
		want = append(want, cmd)
	}
	in.WriteString("\x1b[A\x1b[A\x1b[A\x1b[B\r")
	want = append(want, "command-entry-8")
	in.WriteString("\x1b[A\x1b[Bok\r")
	want = append(want, "ok")

	p := &fakePort{in: bytes.NewReader(in.Bytes())}
	c := NewConsole(p)
	for i, w := range want {
		line, st := c.ReadLine("> ")
		if st != StatusOK {
			t.Fatalf("step %d: status = %v, want StatusOK", i, st)
		}
		if string(line) != w {
			t.Fatalf("step %d: got %q, want %q", i, line, w)
		}
		c.AppendHistory(line)
	}
}

func TestRawLineDoesNotAffectHistory(t *testing.T) {
	const tokPass Token = 1
	kws := []Keyword{{"pass", tokPass}}
	p := &fakePort{in: bytes.NewReader([]byte("pass\rtop secret\r\x1b[A\ranother secret\rquit\r"))}
	c := NewConsole(p)
	var secrets []string
	Run(c, "$ ", kws, kws, func(tok Token, par *Parser) {
		if tok == tokPass {
			raw, st := c.RawLine("pw: ")
			if st == StatusOK {
				secrets = append(secrets, string(raw))
			}
		}
	})
	if len(secrets) != 2 || secrets[0] != "top secret" || secrets[1] != "another secret" {
		t.Fatalf("secrets = %q", secrets)
	}
	if bytes.Contains(c.hist.buf[:c.hist.used], []byte("secret")) {
		t.Fatalf("RawLine leaked into history buffer %q", c.hist.buf[:c.hist.used])
	}
}
