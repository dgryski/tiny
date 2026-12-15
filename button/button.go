package button

// Pin is the input the Detector samples. machine.Pin satisfies it.
type Pin interface {
	Get() bool
}

// Event represents a recognized user action on the button.
type Event uint8

const (
	EventNone            Event = iota
	EventPress                 // sent on release, or once DoublePress expires
	EventDoublePress           // second press within DoublePress, sent on its release
	EventLongPress             // held for LongPress
	EventDoubleLongPress       // second press held for LongPress
	EventRepeat                // sent every Repeat while a long press is held
	EventDown                  // debounced press, only sent when Config.Edges is set
	EventUp                    // debounced release, only sent when Config.Edges is set
)

const (
	eventNames = "NonePressDoublePressLongPressDoubleLongPressRepeatDownUp"
	eventIndex = "\x00\x04\x09\x14\x1d\x2c\x32\x36\x38"
)

func (e Event) String() string {
	if int(e) < len(eventIndex)-1 {
		return eventNames[eventIndex[e]:eventIndex[e+1]]
	}
	return "Unknown"
}

// Config holds the detector settings. Times are in milliseconds.
// A zero LongPress, DoublePress or Repeat turns that gesture off.
type Config struct {
	Debounce    uint32 // how long a level must be stable to be accepted
	LongPress   uint32
	DoublePress uint32 // max gap between release and the second press
	Repeat      uint32
	ActiveLow   bool // pressed reads low, as with a pull-up
	Edges       bool // also send EventDown and EventUp
}

// DefaultConfig returns timings suited to tactile buttons.
func DefaultConfig() Config {
	return Config{
		Debounce:    25,
		LongPress:   700,
		DoublePress: 250,
		ActiveLow:   true,
	}
}

type state uint8

const (
	stateIdle state = iota
	statePressed
	stateLongPressed
	stateWaitSecondPress
	stateDoublePressed
	stateWaitRelease
)

// Detector debounces a pin and turns presses into events.
type Detector struct {
	pin    Pin
	cfg    Config
	last   uint32 // previous UpdateAt time
	stable uint32 // ms since the raw level changed, saturating
	timer  uint32 // ms since the state started or last repeat, saturating
	queue  uint16 // pending events, 4 bits each, oldest in the low bits
	state  state
	raw    bool
	down   bool
	synced bool // last holds a real UpdateAt time
}

// New returns a Detector. The pin must already be configured as an input.
// Start from DefaultConfig and change what you need.
func New(pin Pin, cfg Config) Detector {
	d := Detector{pin: pin, cfg: cfg}
	d.raw = pin.Get() != cfg.ActiveLow
	d.down = d.raw
	return d
}

// Pressed reports the debounced button state.
func (d *Detector) Pressed() bool {
	return d.down
}

// Update samples the pin and returns the next event. elapsed is the number
// of milliseconds since the previous call. Call it every few milliseconds.
func (d *Detector) Update(elapsed uint32) Event {
	return d.update(elapsed, d.pin.Get() != d.cfg.ActiveLow)
}

// UpdateAt is like Update but takes a millisecond clock that may wrap.
// Use either Update or UpdateAt on a Detector, not both.
func (d *Detector) UpdateAt(now uint32) Event {
	if !d.synced {
		d.synced = true
		d.last = now
	}
	elapsed := now - d.last
	d.last = now
	return d.Update(elapsed)
}

// Wait reports the milliseconds until the next timeout or queued event.
// When ok is false, nothing can happen until the pin changes level.
func (d *Detector) Wait() (ms uint32, ok bool) {
	if d.queue != 0 {
		return 0, true
	}
	if d.raw != d.down {
		ms, ok = rem(d.cfg.Debounce, d.stable), true
	}
	var t uint32
	var tok bool
	switch d.state {
	case statePressed, stateDoublePressed:
		if d.cfg.LongPress > 0 {
			t, tok = rem(d.cfg.LongPress, d.timer), true
		}
	case stateWaitSecondPress:
		if !d.raw {
			t, tok = rem(d.cfg.DoublePress, d.timer), true
		}
	case stateLongPressed:
		if d.cfg.Repeat > 0 {
			t, tok = rem(d.cfg.Repeat, d.timer), true
		}
	}
	if tok && (!ok || t < ms) {
		return t, true
	}
	return ms, ok
}

func rem(limit, cur uint32) uint32 {
	if cur >= limit {
		return 0
	}
	return limit - cur
}

func satAdd(a, b uint32) uint32 {
	if s := a + b; s >= a {
		return s
	}
	return 0xffffffff
}

func (d *Detector) update(elapsed uint32, raw bool) Event {
	d.stable = satAdd(d.stable, elapsed)
	d.timer = satAdd(d.timer, elapsed)
	if raw != d.raw {
		d.raw = raw
		d.stable = 0
	}

	down, up := false, false
	if raw != d.down && d.stable >= d.cfg.Debounce {
		d.down = raw
		down, up = raw, !raw
		if d.cfg.Edges {
			if down {
				d.push(EventDown)
			} else {
				d.push(EventUp)
			}
		}
	}

	d.push(d.step(down, up))
	return d.pop()
}

func (d *Detector) enter(s state) {
	d.state = s
	d.timer = 0
}

func (d *Detector) step(down, up bool) Event {
	switch d.state {
	case stateIdle:
		if down {
			d.enter(statePressed)
		}

	case statePressed:
		if up {
			if d.cfg.DoublePress > 0 {
				d.enter(stateWaitSecondPress)
				return EventNone
			}
			d.state = stateIdle
			return EventPress
		}
		if d.held() {
			d.enter(stateLongPressed)
			return EventLongPress
		}

	case stateWaitSecondPress:
		if down {
			if d.cfg.LongPress > 0 {
				d.enter(stateDoublePressed)
				return EventNone
			}
			d.state = stateWaitRelease
			return EventDoublePress
		}
		// A press that started inside the window may still be settling.
		if !d.raw && d.timer >= d.cfg.DoublePress {
			d.state = stateIdle
			return EventPress
		}

	case stateDoublePressed:
		if up {
			d.state = stateIdle
			return EventDoublePress
		}
		if d.held() {
			d.enter(stateLongPressed)
			return EventDoubleLongPress
		}

	case stateWaitRelease:
		if up {
			d.state = stateIdle
		}

	case stateLongPressed:
		if up {
			d.state = stateIdle
		} else if d.cfg.Repeat > 0 && d.timer >= d.cfg.Repeat {
			d.timer = 0
			return EventRepeat
		}
	}
	return EventNone
}

func (d *Detector) held() bool {
	return d.cfg.LongPress > 0 && d.timer >= d.cfg.LongPress
}

// push appends e to the queue. Pushing EventNone does nothing.
func (d *Detector) push(e Event) {
	for shift := 0; shift < 16; shift += 4 {
		if d.queue>>shift&0xf == 0 {
			d.queue |= uint16(e) << shift
			return
		}
	}
}

func (d *Detector) pop() Event {
	e := Event(d.queue & 0xf)
	d.queue >>= 4
	return e
}
