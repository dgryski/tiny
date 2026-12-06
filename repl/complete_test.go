//go:build !repl.nocomplete

package repl

import (
	"bytes"
	"testing"
)

func TestComplete(t *testing.T) {
	const (
		tokEat Token = iota + 1
		tokEcho
	)
	kws := []Keyword{
		{"eat", tokEat},
		{"echo", tokEcho},
	}

	p := &fakePort{in: bytes.NewReader([]byte("e\tcho\thi\rquit\r"))}
	c := NewConsole(p)
	var got string
	Run(c, "$ ", kws, kws, func(tok Token, par *Parser) {
		if tok == tokEcho && par.Next() == TokWord {
			got = string(par.Text())
		}
	})
	if got != "hi" {
		t.Errorf("got = %q, want \"hi\"", got)
	}
	if out := p.out.String(); !bytes.Contains([]byte(out), []byte("eat  echo\r\n$ e")) {
		t.Errorf("multi-tab output missing prompt reprint: %q", out)
	}
}
