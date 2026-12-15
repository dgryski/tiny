package main

import (
	"machine"
	"time"

	"github.com/dgryski/tiny/button"
)

func buttonHandler(pin machine.Pin) {
	btnPin := machine.D1
	btnPin.Configure(machine.PinConfig{
		Mode: machine.PinInputPullup,
	})

	cfg := button.DefaultConfig()
	cfg.Repeat = 500
	btn := button.New(btnPin, cfg)

	for {

		switch btn.Update(2) {
		case button.EventPress:
			println("Single press")
		case button.EventDoublePress:
			println("Double press")
		case button.EventDoubleLongPress:
			println("Double long press")
		case button.EventLongPress:
			println("Long press")
		case button.EventRepeat:
			println("still pressed")
		}

		time.Sleep(2 * time.Millisecond)
	}

}

func ledHandler(pin machine.Pin) {
	led := machine.D0
	led.Configure(machine.PinConfig{Mode: machine.PinOutput})

	for {
		led.High()
		time.Sleep(time.Millisecond * 333)

		led.Low()
		time.Sleep(time.Millisecond * 333)
	}
}

func tickHandler(t time.Duration) {
	for {
		time.Sleep(t)
		println("tick")
	}
}

func main() {

	time.Sleep(2 * time.Second)

	println("waiting for buttons")

	go buttonHandler(machine.D1)
	go ledHandler(machine.D0)
	go tickHandler(time.Second)

}
