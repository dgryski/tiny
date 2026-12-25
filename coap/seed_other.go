//go:build !(tinygo && machine.hwrng)

package coap

func hwSeed() uint32 { return 0 }
