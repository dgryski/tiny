//go:build !repl.nohistory

package repl

const histBufSize = 128

// Entries are packed as [len][bytes][len] for two-way cursor steps.
type historyState struct {
	buf  [histBufSize]byte
	used uint8
}

func (c *Console) replaceBytes(b []byte) {
	c.eraseLine()
	if len(b) > lineBufSize {
		b = b[:lineBufSize]
	}
	c.bufLen = uint8(copy(c.line[:], b))
	for i := uint8(0); i < c.bufLen; i++ {
		c.writeByte(c.line[i])
	}
}

func (c *Console) historyCursor() uint8 {
	return c.hist.used
}

func (c *Console) historyUp(cursor *uint8) {
	pos := *cursor
	if pos == 0 {
		return
	}
	n := c.hist.buf[pos-1]
	pos -= n + 2
	*cursor = pos
	c.replaceBytes(c.hist.buf[pos+1 : pos+1+n])
}

func (c *Console) historyDown(cursor *uint8) {
	pos := *cursor
	if pos >= c.hist.used {
		return
	}
	n := c.hist.buf[pos]
	pos += n + 2
	*cursor = pos
	if pos < c.hist.used {
		m := c.hist.buf[pos]
		c.replaceBytes(c.hist.buf[pos+1 : pos+1+m])
	} else {
		c.eraseLine()
	}
}

func (c *Console) AppendHistory(line []byte) {
	if len(line) == 0 || len(line)+2 > histBufSize {
		return
	}
	n := uint8(len(line))
	used := c.hist.used
	if used > 0 {
		prevLen := c.hist.buf[used-1]
		if prevLen == n {
			prevStart := used - 1 - prevLen
			same := true
			for i := uint8(0); i < n; i++ {
				if c.hist.buf[prevStart+i] != line[i] {
					same = false
					break
				}
			}
			if same {
				return
			}
		}
	}
	need := n + 2
	for uint16(used)+uint16(need) > histBufSize {
		drop := c.hist.buf[0] + 2
		copy(c.hist.buf[:], c.hist.buf[drop:used])
		used -= drop
	}
	c.hist.buf[used] = n
	copy(c.hist.buf[used+1:], line)
	c.hist.buf[used+1+n] = n
	c.hist.used = used + need
}
