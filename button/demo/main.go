package main

import (
	"machine"
	"time"

	"github.com/dgryski/tiny/button"
)

func newButton(pin machine.Pin) button.Detector {
	pin.Configure(machine.PinConfig{
		Mode: machine.PinInputPullup,
	})
	cfg := button.DefaultConfig()
	cfg.Repeat = 500
	return button.New(pin, cfg)
}

func printEvent(prefix string, e button.Event) {
	var msg string
	switch e {
	case button.EventPress:
		msg = "Single press"
	case button.EventDoublePress:
		msg = "Double press"
	case button.EventDoubleLongPress:
		msg = "Double long press"
	case button.EventLongPress:
		msg = "Long press"
	case button.EventRepeat:
		msg = "still pressed"
	default:
		return
	}
	print(prefix)
	println(msg)
}

func buttonHandler(pin machine.Pin) {
	btn := newButton(pin)
	for {
		printEvent("", btn.Update(2))
		time.Sleep(2 * time.Millisecond)
	}
}

func buttonIRQHandler(pin machine.Pin) {
	btn := newButton(pin)
	irq := make(chan struct{}, 1)
	err := pin.SetInterrupt(machine.PinToggle, func(machine.Pin) {
		select {
		case irq <- struct{}{}:
		default:
		}
	})
	if err != nil {
		println("interrupt:", err.Error())
		return
	}

	timer := time.NewTimer(time.Hour)
	timer.Stop()

	for {
		select {
		case <-irq:
		default:
		}

		printEvent("irq ", btn.UpdateAt(uint32(time.Now().UnixMilli())))

		ms, ok := btn.Wait()
		if !ok {
			<-irq
			continue
		}
		if ms == 0 {
			continue
		}

		timer.Reset(time.Duration(ms) * time.Millisecond)
		select {
		case <-irq:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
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

	println("starting button handler")
	go buttonHandler(machine.D1)
	println("starting irq handler")
	go buttonIRQHandler(machine.D2)
	println("starting led handler")
	go ledHandler(machine.D0)
	println("starting tick handler")
	go tickHandler(time.Second)

	// block main thread
	ch := make(chan struct{})
	<-ch
}
