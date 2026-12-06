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
			if e := d.update(1, s.raw); e != EventNone {
				evs = append(evs, e)
			}
		}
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
	}
	for _, tt := range tests {
		d := New(&fakePin{high: tt.cfg.ActiveLow}, tt.cfg)
		got := run(&d, tt.segs)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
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
		if e := d.Update(dt); e != EventNone {
			evs = append(evs, e)
		}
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
		if e := d.UpdateAt(now); e != EventNone {
			evs = append(evs, e)
		}
	}
	if want := []Event{EventLongPress}; !slices.Equal(evs, want) {
		t.Errorf("got %v, want %v", evs, want)
	}
}
