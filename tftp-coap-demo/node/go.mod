module tftp-coap-node

go 1.27.3

replace (
	github.com/dgryski/tiny => ../..
	github.com/soypat/cyw43439 => /Users/dgryski/go/src/github.com/soypat/cyw43439
	tinygo.org/x/drivers => /Users/dgryski/go/src/github.com/tinygo-org/drivers
	tinygo.org/x/espradio => /Users/dgryski/go/src/github.com/tinygo-org/espradio
)

require (
	github.com/dgryski/tiny v0.0.0
	github.com/soypat/cyw43439 v0.0.0-00010101000000-000000000000
	github.com/soypat/lneto v0.4.1-0.20261215172149-d121c124f3d9
	tinygo.org/x/drivers v0.37.0
	tinygo.org/x/espradio v0.0.0-00010101000000-000000000000
)

require (
	github.com/google/shlex v0.0.0-20191202100458-e7afc7fbc510 // indirect
	github.com/soypat/lcrypto v0.0.0-20261215170214-4153b6aef276 // indirect
	github.com/soypat/seqs v0.0.0-20250124201400-0d65bc7c1710 // indirect
	github.com/tinygo-org/pio v0.3.0 // indirect
	golang.org/x/exp v0.0.0-20241204233417-43b7b7cde48d // indirect
)
