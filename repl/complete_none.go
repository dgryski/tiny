//go:build repl.nocomplete

package repl

type completeState struct{}

func (c *Console) SetKeywords([]Keyword) []Keyword { return nil }

func (c *Console) setPrompt(string) {}
func (c *Console) complete()        {}
