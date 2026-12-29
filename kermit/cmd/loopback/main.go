//go:build tinygo

// Command loopback is the device side of the hardware test. It receives a
// file with Kermit, keeps it in RAM and sends it back under the same name.
package main

import (
	"errors"
	"io"
	"time"

	"github.com/dgryski/tiny/kermit"
)

var (
	store   [maxFile]byte
	storeN  int
	nameBuf [96]byte
	nameN   int

	errFull = errors.New("file too large")
)

type poller struct{ io.ReadWriter }

func (p poller) Read(b []byte) (int, error) {
	n, err := p.ReadWriter.Read(b)
	if n == 0 && err == nil {
		idle()
	}
	return n, err
}

func main() {
	dev := poller{device()}

	eng := kermit.New(dev)
	recvCfg := kermit.Config{
		OnHeader: func(name []byte) error {
			nameN = copy(nameBuf[:], name)
			storeN = 0
			return nil
		},
		OnData: func(p []byte) error {
			if storeN+len(p) > maxFile {
				return errFull
			}
			storeN += copy(store[storeN:], p)
			return nil
		},
	}
	sendCfg := kermit.Config{Timeout: 2 * time.Second}

	for {
		_ = eng.Configure(recvCfg)
		if err := eng.ProcessStream(); err != nil {
			continue
		}
		// Let the peer start listening.
		time.Sleep(200 * time.Millisecond)
		_ = eng.Configure(sendCfg)
		_ = eng.Send(string(nameBuf[:nameN]), store[:storeN])
	}
}
