//go:build repl.nohistory

package repl

type historyState struct{}

func (c *Console) historyCursor() uint8 { return 0 }
func (c *Console) historyUp(*uint8)     {}
func (c *Console) historyDown(*uint8)   {}

func (c *Console) AppendHistory([]byte) {}
