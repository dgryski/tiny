package repl

import (
	"bytes"
	"testing"
)

type fakePort struct {
	in  *bytes.Reader
	out bytes.Buffer
}

func (p *fakePort) WriteByte(b byte) error { return p.out.WriteByte(b) }
func (p *fakePort) ReadByte() (byte, error) {
	b, err := p.in.ReadByte()
	if err != nil {
		return 0x04, nil
	}
	return b, nil
}

func TestReadLine(t *testing.T) {
	p := &fakePort{in: bytes.NewReader([]byte("ab\x7fc\r\nxyz\x03hi\n"))}
	c := NewConsole(p)
	want := []struct {
		line   string
		status Status
	}{
		{"ac", StatusOK},
		{"", StatusInterrupt},
		{"hi", StatusOK},
	}
	for _, w := range want {
		line, st := c.ReadLine("> ")
		if st != w.status {
			t.Fatalf("status = %v, want %v", st, w.status)
		}
		if string(line) != w.line {
			t.Errorf("got %q, want %q", line, w.line)
		}
		if len(line) > 0 {
			c.AppendHistory(line)
		}
	}
	if _, st := c.ReadLine("> "); st != StatusEOF {
		t.Errorf("status = %v, want StatusEOF", st)
	}
}

func TestRunAndRawLine(t *testing.T) {
	const (
		tokEcho Token = iota + 1
		tokPass
		tokQuitShadow
	)
	kws := []Keyword{
		{"echo", tokEcho},
		{"pass", tokPass},
		{"quit", tokQuitShadow},
	}

	var gotEcho string
	var gotPass string
	var gotUnknown bool

	input := "echo hello, world\rpass\rmy\t\x1b[A secret phrase\rbogus\rquit\r"
	p := &fakePort{in: bytes.NewReader([]byte(input))}
	c := NewConsole(p)
	Run(c, "$ ", kws[:2], kws, func(tok Token, par *Parser) {
		switch tok {
		case tokEcho:
			gotEcho = string(par.Rest())
			c.PrintBytes([]byte("line1\nline2"))
		case tokPass:
			raw, st := c.RawLine("passphrase: ")
			if st == StatusOK {
				gotPass = string(raw)
			}
		default:
			gotUnknown = true
			c.Print("unknown command\n")
		}
	})

	if gotEcho != "hello, world" {
		t.Errorf("gotEcho = %q, want \"hello, world\"", gotEcho)
	}
	if gotPass != "my secret phrase" {
		t.Errorf("gotPass = %q, want \"my secret phrase\"", gotPass)
	}
	out := p.out.String()
	if !bytes.Contains([]byte(out), []byte("line1\r\nline2")) {
		t.Errorf("PrintBytes did not translate \\n to \\r\\n: %q", out)
	}
	if !gotUnknown || !bytes.Contains([]byte(out), []byte("unknown command")) {
		t.Errorf("output: %q", out)
	}
}

func TestParser(t *testing.T) {
	const (
		tokPin Token = iota + 1
		tokHigh
	)
	kws := []Keyword{
		{"pin", tokPin},
		{"high", tokHigh},
	}

	p := NewParser([]byte(`pin -13 high extra words`), kws)
	if tok := p.Next(); tok != tokPin {
		t.Fatalf("tok1 = %d, want %d", tok, tokPin)
	}
	if n, ok := p.ReadInt(); !ok || n != -13 {
		t.Fatalf("ReadInt = (%d, %v), want (-13, true)", n, ok)
	}
	if tok := p.Next(); tok != tokHigh {
		t.Fatalf("tok3 = %d, want %d", tok, tokHigh)
	}
	if rest := string(p.Rest()); rest != "extra words" {
		t.Fatalf("Rest = %q, want \"extra words\"", rest)
	}
	if tok := p.Next(); tok != TokEOF {
		t.Fatalf("after Rest tok = %d, want TokEOF", tok)
	}

	p.Reset([]byte(`+42 2147483647 -2147483648 2147483648 -2147483649 99999999999 abc`), kws)
	for _, want := range []int32{42, 2147483647, -2147483648} {
		if n, ok := p.ReadInt(); !ok || n != want || p.Int() != want {
			t.Fatalf("ReadInt = (%d, %v, Int=%d), want (%d, true)", n, ok, p.Int(), want)
		}
	}
	for range 4 {
		if _, ok := p.ReadInt(); ok {
			t.Fatal("ReadInt accepted invalid or overflowing integer")
		}
	}
}

func TestParserZeroAllocs(t *testing.T) {
	const (
		tokPin Token = iota + 1
		tokHigh
	)
	kws := []Keyword{
		{"pin", tokPin},
		{"high", tokHigh},
	}
	line := []byte("pin 13 high")
	var p Parser
	allocs := testing.AllocsPerRun(100, func() {
		p.Reset(line, kws)
		_ = p.Next()
		_, _ = p.ReadInt()
		_ = p.Next()
		_ = p.Next()
	})
	if allocs != 0 {
		t.Errorf("allocs = %v, want 0", allocs)
	}
}
