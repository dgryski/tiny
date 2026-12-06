//go:build !repl.nocomplete

package repl

type completeState struct {
	prompt   string
	keywords []Keyword
}

func (c *Console) SetKeywords(kws []Keyword) []Keyword {
	prev := c.comp.keywords
	c.comp.keywords = kws
	return prev
}

func (c *Console) setPrompt(prompt string) {
	c.comp.prompt = prompt
}

func (c *Console) replaceString(s string) {
	c.eraseLine()
	if len(s) > lineBufSize {
		s = s[:lineBufSize]
	}
	c.bufLen = uint8(copy(c.line[:], s))
	c.writeString(s)
}

func hasPrefixBytes(s string, p []byte) bool {
	if len(s) < len(p) {
		return false
	}
	for i := uint8(0); i < uint8(len(p)); i++ {
		if s[i] != p[i] {
			return false
		}
	}
	return true
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}

func (c *Console) complete() {
	kws := c.comp.keywords
	if len(kws) == 0 {
		return
	}
	line := c.line[:c.bufLen]
	var count uint8
	var first string
	for i := range kws {
		if hasPrefixBytes(kws[i].Name, line) {
			if count == 0 {
				first = kws[i].Name
			}
			count++
		}
	}
	switch count {
	case 0:
	case 1:
		c.replaceString(first)
		if c.bufLen < lineBufSize {
			c.line[c.bufLen] = ' '
			c.bufLen++
			c.writeByte(' ')
		}
	default:
		c.writeString("\r\n")
		prefix := first
		printed := false
		for i := range kws {
			k := kws[i].Name
			if !hasPrefixBytes(k, line) {
				continue
			}
			if printed {
				c.writeString("  ")
			}
			c.writeString(k)
			printed = true
			for !hasPrefix(k, prefix) {
				prefix = prefix[:len(prefix)-1]
			}
		}
		c.writeString("\r\n")
		c.writeString(c.comp.prompt)
		if len(prefix) > lineBufSize {
			prefix = prefix[:lineBufSize]
		}
		c.bufLen = uint8(copy(c.line[:], prefix))
		c.writeString(prefix)
	}
}
