# coap

Minimal CoAP client (RFC 7252) with Block2 block-wise downloads (RFC 7959) for TinyGo.

Unlike TFTP, CoAP uses a single server UDP port (default 5683) for the entire
exchange, so it works over a connected UDP socket with standard CoAP servers
(such as `github.com/plgd-dev/go-coap/v3`).

## Usage

```go
link, dev := probe.Probe()
// ... link.NetConnect(...) ...

client := coap.New(dev)
var buf bytes.Buffer
code, n, err := client.Get("192.168.1.10:5683", "/config.txt", &buf)
```

## Notes

- Do not share a `Client` between goroutines.
- `Config` zero values select the defaults (2 s timeout, 4 retries, 512-byte blocks).
  `Retries` is capped at `MaxRetries`.
- Paths are split into one `Uri-Path` option per segment, keeping empty segments,
  and percent-encoded bytes are decoded (RFC 7252 section 6.4).
- Block2 transfers check block numbers, sizes and ETags and fail with
  `ErrBlockMismatch` or `ErrETagMismatch` rather than restarting.
- For POST and PUT with a Block2 response, later blocks are fetched by repeating
  the request with no payload (RFC 7959 section 2.7). The server must keep the
  result of the first request, or the side effect may run again.
- Messages are limited to 1152 bytes (RFC 7252 section 4.6).
