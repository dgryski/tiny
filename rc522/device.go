package rc522

type spiBus interface {
	Transfer(byte) (byte, error)
}

type pin interface {
	High()
	Low()
}

type Device struct {
	bus   spiBus
	cs    pin
	reset pin
	rx    [fifoSize]byte
}

func New(bus spiBus, cs, reset pin) *Device {
	return &Device{bus: bus, cs: cs, reset: reset}
}

func (d *Device) initPins() {
	configureOutput(d.cs)
	d.cs.High()
	configureOutput(d.reset)
	d.reset.High()
}
