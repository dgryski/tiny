// Package repl implements a line editor and lexer for a serial console.
package repl

import (
	"runtime"
)

// Port is the serial interface used by Console.
type Port interface {
	WriteByte(byte) error
	ReadByte() (byte, error)
}

type Status uint8

const (
	StatusOK Status = iota
	StatusInterrupt
	StatusEOF
)

// Token identifies a lexed token. Caller keyword IDs must be positive.
type Token int8

const (
	TokEOF  Token = 0
	TokWord Token = -1
	TokInt  Token = -2
)

type Keyword struct {
	Name string
	ID   Token
}

const maxParseLen = 255

type Parser struct {
	buf      []byte
	keywords []Keyword
	intVal   int32
	pos      uint8
	tokStart uint8
	tokEnd   uint8
}

// NewParser scans up to 255 bytes of buf.
func NewParser(buf []byte, keywords []Keyword) Parser {
	var p Parser
	p.Reset(buf, keywords)
	return p
}

// Reset scans up to 255 bytes of buf.
func (p *Parser) Reset(buf []byte, keywords []Keyword) {
	if len(buf) > maxParseLen {
		buf = buf[:maxParseLen]
	}
	p.buf = buf
	p.keywords = keywords
	p.intVal = 0
	p.pos = 0
	p.tokStart = 0
	p.tokEnd = 0
}

func (p *Parser) skipSpace() {
	n := uint8(len(p.buf))
	for p.pos < n && (p.buf[p.pos] == ' ' || p.buf[p.pos] == '\t') {
		p.pos++
	}
}

func (p *Parser) scanToken() ([]byte, bool) {
	p.skipSpace()
	n := uint8(len(p.buf))
	if p.pos >= n {
		p.tokStart, p.tokEnd = p.pos, p.pos
		return nil, false
	}
	start := p.pos
	for p.pos < n && p.buf[p.pos] != ' ' && p.buf[p.pos] != '\t' {
		p.pos++
	}
	p.tokStart, p.tokEnd = start, p.pos
	return p.buf[start:p.pos], true
}

// Text returns the last token bytes, aliasing the input buffer.
func (p *Parser) Text() []byte {
	return p.buf[p.tokStart:p.tokEnd]
}

func (p *Parser) Int() int32 {
	return p.intVal
}

// Rest consumes and returns the remaining bytes after leading spaces.
func (p *Parser) Rest() []byte {
	p.skipSpace()
	b := p.buf[p.pos:]
	p.tokStart = p.pos
	p.tokEnd = uint8(len(p.buf))
	p.pos = p.tokEnd
	return b
}

func (p *Parser) Next() Token {
	w, ok := p.scanToken()
	if !ok {
		return TokEOF
	}
	for i := range p.keywords {
		if equalBytes(p.keywords[i].Name, w) {
			return p.keywords[i].ID
		}
	}
	if v, ok := parseInt32(w); ok {
		p.intVal = v
		return TokInt
	}
	return TokWord
}

// ReadInt scans a signed decimal int32 token.
func (p *Parser) ReadInt() (int32, bool) {
	w, ok := p.scanToken()
	if !ok || len(w) == 0 {
		return 0, false
	}
	v, ok := parseInt32(w)
	if ok {
		p.intVal = v
	}
	return v, ok
}

func parseInt32(b []byte) (int32, bool) {
	n := uint8(len(b))
	if n == 0 {
		return 0, false
	}
	var i uint8
	neg := false
	if b[0] == '-' || b[0] == '+' {
		neg = b[0] == '-'
		i = 1
		if n == 1 {
			return 0, false
		}
	}
	limit := uint32(0x7fffffff)
	if neg {
		limit = 0x80000000
	}
	var u uint32
	for ; i < n; i++ {
		d := b[i] - '0'
		if d > 9 || u > 214748364 {
			return 0, false
		}
		// Shift and add avoids linking __mulsi3 on 8-bit targets.
		u = (u << 3) + (u << 1) + uint32(d)
		if u > limit {
			return 0, false
		}
	}
	if neg {
		return -int32(u), true
	}
	return int32(u), true
}

func equalBytes(s string, b []byte) bool {
	if len(s) != len(b) {
		return false
	}
	for i := uint8(0); i < uint8(len(b)); i++ {
		if s[i] != b[i] {
			return false
		}
	}
	return true
}

const lineBufSize = 48

type Console struct {
	writeByteFn func(byte) error
	readByteFn  func() (byte, error)
	line        [lineBufSize]byte
	bufLen      uint8
	lastCR      bool
	hist        historyState
	comp        completeState
}

func NewConsole[P Port](port P) *Console {
	return &Console{
		writeByteFn: port.WriteByte,
		readByteFn:  port.ReadByte,
	}
}

func (c *Console) Write(p []byte) (int, error) {
	for i := 0; i < len(p); i++ {
		if err := c.writeByteFn(p[i]); err != nil {
			return i, err
		}
	}
	return len(p), nil
}

func (c *Console) writeByte(b byte) {
	_ = c.writeByteFn(b)
}

func (c *Console) writeString(s string) {
	for i := 0; i < len(s); i++ {
		c.writeByte(s[i])
	}
}

// Print writes s, translating \n to \r\n.
func (c *Console) Print(s ...string) {
	for _, x := range s {
		for i := 0; i < len(x); i++ {
			if x[i] == '\n' {
				c.writeByte('\r')
			}
			c.writeByte(x[i])
		}
	}
}

// PrintBytes writes b, translating \n to \r\n.
func (c *Console) PrintBytes(b []byte) {
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			c.writeByte('\r')
		}
		c.writeByte(b[i])
	}
}

func (c *Console) readByte() byte {
	for {
		b, err := c.readByteFn()
		if err == nil {
			return b
		}
		runtime.Gosched()
	}
}

func (c *Console) eraseLine() {
	for i := uint8(0); i < c.bufLen; i++ {
		c.writeString("\b \b")
	}
	c.bufLen = 0
}

// ReadLine reads one line with tab completion and history recall.
// The returned slice aliases c's buffer until the next ReadLine or RawLine call.
func (c *Console) ReadLine(prompt string) ([]byte, Status) {
	return c.readLine(prompt, true)
}

// RawLine prints prompt and reads one line without tab completion or history.
// The returned slice aliases c's buffer until the next ReadLine or RawLine call.
func (c *Console) RawLine(prompt string) ([]byte, Status) {
	return c.readLine(prompt, false)
}

func (c *Console) readLine(prompt string, interactive bool) ([]byte, Status) {
	var hist uint8
	if interactive {
		c.setPrompt(prompt)
		hist = c.historyCursor()
	}
	c.writeString(prompt)
	c.bufLen = 0
	for {
		b := c.readByte()
		cr := c.lastCR
		c.lastCR = b == '\r'
		switch b {
		case '\n':
			if cr {
				continue
			}
			fallthrough
		case '\r':
			c.writeString("\r\n")
			return c.line[:c.bufLen], StatusOK
		case 0x03:
			c.writeString("^C\r\n")
			c.bufLen = 0
			return nil, StatusInterrupt
		case 0x04:
			if c.bufLen == 0 {
				c.writeString("\r\n")
				return nil, StatusEOF
			}
		case 0x08, 0x7f:
			if c.bufLen > 0 {
				c.bufLen--
				c.writeString("\b \b")
			}
		case 0x15:
			c.eraseLine()
		case '\t':
			if interactive {
				c.complete()
			}
		case 0x1b:
			if c.readByte() != '[' {
				continue
			}
			k := c.readByte()
			if !interactive {
				continue
			}
			switch k {
			case 'A':
				c.historyUp(&hist)
			case 'B':
				c.historyDown(&hist)
			}
		default:
			if b >= ' ' && b < 0x7f && c.bufLen < lineBufSize {
				c.line[c.bufLen] = b
				c.bufLen++
				c.writeByte(b)
			}
		}
	}
}

// Run reads and dispatches commands until "q", "quit", or Ctrl-D.
// commands is used in order for "help" output and tab completion.
func Run(c *Console, prompt string, commands, keywords []Keyword, handle func(tok Token, p *Parser)) {
	saved := c.SetKeywords(commands)
	defer c.SetKeywords(saved)

	var p Parser
	for {
		line, status := c.ReadLine(prompt)
		if status == StatusEOF {
			break
		}
		if status != StatusOK {
			continue
		}

		p.Reset(line, keywords)
		p.skipSpace()
		if p.pos >= uint8(len(line)) {
			continue
		}

		c.AppendHistory(line)

		tok := p.Next()
		w := p.Text()
		if equalBytes("h", w) || equalBytes("help", w) {
			c.Print("h[elp], q[uit], commands:\n")
			for i := range commands {
				c.Print(commands[i].Name, "\n")
			}
			continue
		}
		if equalBytes("q", w) || equalBytes("quit", w) {
			c.Print("bye\n")
			return
		}

		handle(tok, &p)
	}

	c.Print("bye\n")
}
