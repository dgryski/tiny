// Demo serial shell with echo and GPIO commands.
// Build with tinygo flash -target arduino-nano -gc=leaking .
package main

import (
	"machine"

	"github.com/dgryski/tiny/repl"
)

const (
	tokEcho repl.Token = iota + 1
	tokLED
	tokPin
	tokWiFi
	tokOn
	tokOff
	tokHigh
	tokLow
	tokRead
)

var keywords = []repl.Keyword{
	{"echo", tokEcho},
	{"led", tokLED},
	{"pin", tokPin},
	{"wifi", tokWiFi},
	{"on", tokOn},
	{"off", tokOff},
	{"high", tokHigh},
	{"low", tokLow},
	{"read", tokRead},
}

var (
	wifiSSID [32]byte
	wifiPass [32]byte
)

func main() {
	con := repl.NewConsole(machine.Serial)
	commands := keywords[:4]

	for {
		con.Print("\nType help for commands.\n")
		repl.Run(con, "$ ", commands, keywords, func(tok repl.Token, p *repl.Parser) {
			switch tok {
			case tokEcho:
				con.PrintBytes(p.Rest())
				con.Print("\n")

			case tokLED:
				arg := p.Next()
				if p.Next() != repl.TokEOF || (arg != tokOn && arg != tokOff && !(arg == repl.TokInt && (p.Int() == 0 || p.Int() == 1))) {
					con.Print("usage: led on|off\n")
					return
				}
				machine.LED.Configure(machine.PinConfig{Mode: machine.PinOutput})
				machine.LED.Set(arg == tokOn || (arg == repl.TokInt && p.Int() == 1))

			case tokPin:
				n, ok := p.ReadInt()
				if !ok || n < 0 || n > 255 {
					con.Print("usage: pin <n> high|low|read\n")
					return
				}
				mode := p.Next()
				if p.Next() != repl.TokEOF {
					con.Print("usage: pin <n> high|low|read\n")
					return
				}
				pin := machine.Pin(n)
				switch mode {
				case tokHigh, tokLow:
					pin.Configure(machine.PinConfig{Mode: machine.PinOutput})
					pin.Set(mode == tokHigh)
				case tokRead:
					pin.Configure(machine.PinConfig{Mode: machine.PinInputPullup})
					if pin.Get() {
						con.Print("high\n")
					} else {
						con.Print("low\n")
					}
				default:
					con.Print("usage: pin <n> high|low|read\n")
				}

			case tokWiFi:
				raw, st := con.RawLine("SSID: ")
				if st != repl.StatusOK || len(raw) == 0 {
					return
				}
				ssidLen := copy(wifiSSID[:], raw)
				raw, st = con.RawLine("Password: ")
				if st != repl.StatusOK {
					return
				}
				passLen := copy(wifiPass[:], raw)
				_ = passLen
				con.Print("connecting to ")
				con.PrintBytes(wifiSSID[:ssidLen])
				con.Print("\n")

			default:
				con.Print("unknown command, try `help`\n")
			}
		})
	}
}
