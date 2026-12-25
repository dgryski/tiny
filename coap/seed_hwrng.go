//go:build tinygo && machine.hwrng

package coap

import "machine"

func hwSeed() uint32 {
	v, err := machine.GetRNG()
	if err != nil {
		return 0
	}
	return v
}
