# tftp

Minimal TFTP client (RFC 1350) for TinyGo.

## Single-port mode

TinyGo's `netdev` interface does not currently support per-packet UDP addresses
(`SendTo`/`RecvFrom`). This client uses a connected UDP socket via `netdev.Netdever`
(or an external `tftp.Conn`), so the TFTP server must run in single-port mode rather
than switching to an ephemeral transfer port (TID).

For example, `github.com/pin/tftp/v3` supports this with `server.EnableSinglePort()`.

The client relies on the driver's connected UDP socket to drop packets from other
hosts and ports. It does not check transfer IDs itself (RFC 1350 section 4).

## Limitations

- Only downloads (RRQ) are supported.
- Block numbers wrap from 65535 to 0. Servers that wrap to 1 are not supported.
- Only IPv4 server addresses are accepted.
- A `Client` is not safe for concurrent use.

## Usage

```go
link, dev := probe.Probe()
// ... link.NetConnect(...) ...

client := tftp.New(dev)
var buf bytes.Buffer
n, err := client.Get("192.168.1.10:6969", "config.txt", &buf)
```
