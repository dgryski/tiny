//go:build tinygo

package rc522

import "machine"

func configureOutput(p pin) {
	if mp, ok := p.(machine.Pin); ok {
		mp.Configure(machine.PinConfig{Mode: machine.PinOutput})
	}
}
