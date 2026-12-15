package button

import (
	"slices"
	"testing"
)

type seg struct {
	raw bool
	ms  int
}

// run feeds raw levels sampled every ms and returns the events seen.
func run(d *Detector, segs []seg) []Event {
	var evs []Event
	for _, s := range segs {
		for i := 0; i < s.ms; i++ {
			evs = collect(evs, d.update(1, s.raw))
		}
	}
	return evs
}

// collect appends e to evs unless it is EventNone.
func collect(evs []Event, e Event) []Event {
	if e != EventNone {
		evs = append(evs, e)
	}
	return evs
}

func TestEvents(t *testing.T) {
	noDouble := DefaultConfig()
	noDouble.DoublePress = 0

	noLong := DefaultConfig()
	noLong.LongPress = 0

	repeat := DefaultConfig()
	repeat.Repeat = 100

	edges := DefaultConfig()
	edges.Edges = true

	noLongEdges := noLong
	noLongEdges.Edges = true

	noLongRepeat := noLong
	noLongRepeat.Repeat = 100

	tests := []struct {
		name string
		cfg  Config
		segs []seg
		want []Event
	}{
		{"glitch", DefaultConfig(), []seg{{true, 10}, {false, 500}}, nil},
		{"single", DefaultConfig(), []seg{{true, 100}, {false, 500}}, []Event{EventPress}},
		{"bouncy single", DefaultConfig(), []seg{{true, 3}, {false, 2}, {true, 100}, {false, 3}, {true, 2}, {false, 500}}, []Event{EventPress}},
		{"long", DefaultConfig(), []seg{{true, 1000}, {false, 500}}, []Event{EventLongPress}},
		{"double", DefaultConfig(), []seg{{true, 100}, {false, 100}, {true, 100}, {false, 500}}, []Event{EventDoublePress}},
		{"double long", DefaultConfig(), []seg{{true, 100}, {false, 100}, {true, 1000}, {false, 500}}, []Event{EventDoubleLongPress}},
		{"slow second press", DefaultConfig(), []seg{{true, 100}, {false, 400}, {true, 100}, {false, 500}}, []Event{EventPress, EventPress}},
		// Second press starts just inside the window but settles after it.
		{"late bouncy second press", DefaultConfig(), []seg{{true, 100}, {false, 255}, {true, 2}, {false, 2}, {true, 100}, {false, 500}}, []Event{EventDoublePress}},
		{"no double", noDouble, []seg{{true, 100}, {false, 100}, {true, 100}, {false, 100}}, []Event{EventPress, EventPress}},
		{"no long", noLong, []seg{{true, 2000}, {false, 500}}, []Event{EventPress}},
		{"repeat", repeat, []seg{{true, 1000}, {false, 500}}, []Event{EventLongPress, EventRepeat, EventRepeat}},
		{"edges", edges, []seg{{true, 100}, {false, 100}, {true, 100}, {false, 500}}, []Event{EventDown, EventUp, EventDown, EventUp, EventDoublePress}},
		{"no long double", noLong, []seg{{true, 100}, {false, 100}, {true, 1000}, {false, 500}}, []Event{EventDoublePress}},
		{"no long edges", noLongEdges, []seg{{true, 100}, {false, 100}, {true, 100}, {false, 500}}, []Event{EventDown, EventUp, EventDown, EventDoublePress, EventUp}},
		{"no long repeat", noLongRepeat, []seg{{true, 100}, {false, 100}, {true, 1000}, {false, 500}}, []Event{EventDoublePress}},
		{"repeat during release debounce", repeat, []seg{{true, 1005}, {false, 500}}, []Event{EventLongPress, EventRepeat, EventRepeat, EventRepeat}},
	}
	for _, tt := range tests {
		d := New(&fakePin{high: tt.cfg.ActiveLow}, tt.cfg)
		got := run(&d, tt.segs)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s (poll): got %v, want %v", tt.name, got, tt.want)
		}

		pin := &fakePin{high: tt.cfg.ActiveLow}
		di := New(pin, tt.cfg)
		got = runInterrupt(pin, &di, tt.segs)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s (interrupt): got %v, want %v", tt.name, got, tt.want)
		}
	}
}

// runInterrupt drives d only on pin edges and Wait deadlines.
func runInterrupt(pin *fakePin, d *Detector, segs []seg) []Event {
	var evs []Event
	now := uint32(0xffffff00)
	d.UpdateAt(now)
	for _, s := range segs {
		high := s.raw != d.cfg.ActiveLow
		end := now + uint32(s.ms)
		if high != pin.high {
			pin.high = high
			evs = collect(evs, d.UpdateAt(now))
		}
		for {
			ms, ok := d.Wait()
			if !ok || ms > end-now {
				break
			}
			now += ms
			evs = collect(evs, d.UpdateAt(now))
		}
		now = end
	}
	return evs
}

type fakePin struct{ high bool }

func (p *fakePin) Get() bool { return p.high }

func TestPressed(t *testing.T) {
	pin := &fakePin{high: true}
	d := New(pin, DefaultConfig())
	d.Update(0)
	if d.Pressed() {
		t.Fatal("pressed while pin is high")
	}

	pin.high = false
	d.Update(1)
	if d.Pressed() {
		t.Fatal("pressed before debounce")
	}
	d.Update(29)
	if !d.Pressed() {
		t.Fatal("not pressed after debounce")
	}
}

func TestString(t *testing.T) {
	if s := EventDoubleLongPress.String(); s != "DoubleLongPress" {
		t.Errorf("got %q", s)
	}
	if s := Event(200).String(); s != "Unknown" {
		t.Errorf("got %q", s)
	}
}

func TestNames(t *testing.T) {
	want := []string{"None", "Press", "DoublePress", "LongPress", "DoubleLongPress", "Repeat", "Down", "Up"}
	for i, w := range want {
		if s := Event(i).String(); s != w {
			t.Errorf("Event(%d) = %q, want %q", i, s, w)
		}
	}
}

func TestSaturate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Repeat = 100
	pin := &fakePin{high: true}
	d := New(pin, cfg)
	d.Update(0xffffffff)
	d.Update(0xffffffff)

	pin.high = false
	var evs []Event
	for _, dt := range []uint32{1, 30, 0xffffffff, 0xffffffff, 50, 100} {
		evs = collect(evs, d.Update(dt))
	}
	want := []Event{EventLongPress, EventRepeat, EventRepeat}
	if !slices.Equal(evs, want) {
		t.Errorf("got %v, want %v", evs, want)
	}
}

func TestUpdateAt(t *testing.T) {
	pin := &fakePin{high: true}
	d := New(pin, DefaultConfig())
	now := uint32(0xffffff00)
	d.UpdateAt(now)

	pin.high = false
	var evs []Event
	for i := 0; i < 1000; i++ {
		now += 2
		evs = collect(evs, d.UpdateAt(now))
	}
	if want := []Event{EventLongPress}; !slices.Equal(evs, want) {
		t.Errorf("got %v, want %v", evs, want)
	}
}

func TestWaitIdleWhileHeld(t *testing.T) {
	pin := &fakePin{high: true}
	d := New(pin, DefaultConfig())
	if _, ok := d.Wait(); ok {
		t.Fatal("active while idle")
	}

	pin.high = false
	d.UpdateAt(100)
	if ms, ok := d.Wait(); !ok || ms != 25 {
		t.Fatalf("debounce wait = (%d, %v), want (25, true)", ms, ok)
	}

	d.UpdateAt(125)
	if ms, ok := d.Wait(); !ok || ms != 700 {
		t.Fatalf("long press wait = (%d, %v), want (700, true)", ms, ok)
	}

	if e := d.UpdateAt(825); e != EventLongPress {
		t.Fatalf("got %v, want EventLongPress", e)
	}
	if _, ok := d.Wait(); ok {
		t.Fatal("active while held after LongPress with Repeat=0")
	}
}
