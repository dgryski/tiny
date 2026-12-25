// Package coap implements a minimal CoAP client (RFC 7252) with Block2
// block-wise downloads (RFC 7959) over a single connected UDP socket.
package coap

import (
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"time"

	"tinygo.org/x/drivers/netdev"
)

const (
	// Default CoAP UDP port from RFC 7252 section 12.6.
	DefaultPort    = 5683
	DefaultTimeout = 2 * time.Second
	DefaultRetries = 4

	// MaxRetries bounds Config.Retries so the doubled timeout stays sane.
	MaxRetries = 8

	coapVersion   = 1
	headerSize    = 4
	maxTokenLen   = 8
	payloadMarker = 0xff
	maxETagLen    = 8
	maxOptLen     = 255
	txBufSize     = 640

	// Message size upper bound from RFC 7252 section 4.6.
	rxBufSize = 1152

	// Block2 values are at most 3 bytes so NUM has 20 bits (RFC 7959 section 2.2).
	maxBlockNum = 1<<20 - 1

	// IANA dynamic port range from RFC 6335 section 6.
	ephemeralPortMin uint16 = 49152
	ephemeralPortMax uint16 = 65535

	// CoAP option numbers from RFC 7252 section 12.2 and RFC 7959 section 2.1.
	optETag          uint16 = 4
	optUriPath       uint16 = 11
	optContentFormat uint16 = 12
	optUriQuery      uint16 = 15
	optBlock2        uint16 = 23
)

// Type is the 2-bit CoAP message type from RFC 7252 section 3.
type Type uint8

const (
	Confirmable     Type = 0
	NonConfirmable  Type = 1
	Acknowledgement Type = 2
	Reset           Type = 3
)

// Code is a CoAP request method or response code from RFC 7252 section 12.1.
type Code uint8

const (
	Empty Code = 0

	// Request method codes (0.xx).
	GET    Code = 1
	POST   Code = 2
	PUT    Code = 3
	DELETE Code = 4

	// Success response codes (2.xx).
	Created  Code = 65
	Deleted  Code = 66
	Valid    Code = 67
	Changed  Code = 68
	Content  Code = 69
	Continue Code = 95

	// Client error response codes (4.xx).
	BadRequest            Code = 128
	Unauthorized          Code = 129
	BadOption             Code = 130
	Forbidden             Code = 131
	NotFound              Code = 132
	MethodNotAllowed      Code = 133
	NotAcceptable         Code = 134
	PreconditionFailed    Code = 140
	RequestEntityTooLarge Code = 141
	UnsupportedMediaType  Code = 143

	// Server error response codes (5.xx).
	InternalServerError  Code = 160
	NotImplemented       Code = 161
	BadGateway           Code = 162
	ServiceUnavailable   Code = 163
	GatewayTimeout       Code = 164
	ProxyingNotSupported Code = 165
)

// Class returns the 3-bit code class.
func (c Code) Class() uint8 { return uint8(c) >> 5 }

// Detail returns the 5-bit code detail.
func (c Code) Detail() uint8 { return uint8(c) & 0x1f }

// IsSuccess reports whether c is a 2.xx success response code.
func (c Code) IsSuccess() bool { return c.Class() == 2 }

func (c Code) String() string {
	switch c {
	case Empty:
		return "Empty"
	case GET:
		return "GET"
	case POST:
		return "POST"
	case PUT:
		return "PUT"
	case DELETE:
		return "DELETE"
	case Created:
		return "2.01 Created"
	case Deleted:
		return "2.02 Deleted"
	case Valid:
		return "2.03 Valid"
	case Changed:
		return "2.04 Changed"
	case Content:
		return "2.05 Content"
	case Continue:
		return "2.31 Continue"
	case BadRequest:
		return "4.00 Bad Request"
	case Unauthorized:
		return "4.01 Unauthorized"
	case BadOption:
		return "4.02 Bad Option"
	case Forbidden:
		return "4.03 Forbidden"
	case NotFound:
		return "4.04 Not Found"
	case MethodNotAllowed:
		return "4.05 Method Not Allowed"
	case NotAcceptable:
		return "4.06 Not Acceptable"
	case PreconditionFailed:
		return "4.12 Precondition Failed"
	case RequestEntityTooLarge:
		return "4.13 Request Entity Too Large"
	case UnsupportedMediaType:
		return "4.15 Unsupported Content-Format"
	case InternalServerError:
		return "5.00 Internal Server Error"
	case NotImplemented:
		return "5.01 Not Implemented"
	case BadGateway:
		return "5.02 Bad Gateway"
	case ServiceUnavailable:
		return "5.03 Service Unavailable"
	case GatewayTimeout:
		return "5.04 Gateway Timeout"
	case ProxyingNotSupported:
		return "5.05 Proxying Not Supported"
	default:
		return "Unknown"
	}
}

// ContentFormat is a CoAP Content-Format media type from RFC 7252 section 12.3.
type ContentFormat uint16

const (
	TextPlain      ContentFormat = 0
	AppLinkFormat  ContentFormat = 40
	AppOctetStream ContentFormat = 42
	AppJSON        ContentFormat = 50
	AppCBOR        ContentFormat = 60
)

// BlockSize is the RFC 7959 section 2.2 SZX exponent (size = 1 << (SZX + 4)).
type BlockSize uint8

const (
	BlockSizeDefault BlockSize = 0
	BlockSize16      BlockSize = 1
	BlockSize32      BlockSize = 2
	BlockSize64      BlockSize = 3
	BlockSize128     BlockSize = 4
	BlockSize256     BlockSize = 5
	BlockSize512     BlockSize = 6
)

func (b BlockSize) szx() uint8 {
	if b == BlockSizeDefault {
		return 5 // 512 bytes
	}
	return uint8(b) - 1
}

// Bytes returns the block size in bytes.
func (b BlockSize) Bytes() int {
	return 1 << (b.szx() + 4)
}

var (
	ErrBlockMismatch = errors.New("coap: invalid block2 sequence")
	ErrETagMismatch  = errors.New("coap: etag changed during block2 transfer")
	ErrInvalidAddr   = errors.New("coap: invalid address")
	ErrInvalidConfig = errors.New("coap: invalid config")
	ErrInvalidPacket = errors.New("coap: invalid packet")
	ErrInvalidPath   = errors.New("coap: invalid path")
	ErrNoNetdev      = errors.New("coap: no netdev configured")
	ErrPacketTooBig  = errors.New("coap: packet too big")
	ErrReset         = errors.New("coap: reset by peer")
	ErrStray         = errors.New("coap: too many unexpected packets")
	ErrTimeout       = errors.New("coap: timeout")
)

// StatusError is returned when the server replies with a non-2.xx CoAP code.
type StatusError struct {
	Code Code
}

func (e StatusError) Error() string {
	return "coap: " + e.Code.String()
}

// Conn is the minimal datagram connection interface used by DoConn and GetConn.
// Both net.Conn and lneto udp.Conn implement it.
type Conn interface {
	io.ReadWriter
	SetReadDeadline(t time.Time) error
}

type netdevConn struct {
	dev      netdev.Netdever
	fd       int
	deadline time.Time
}

func (c *netdevConn) Read(p []byte) (int, error) {
	n, err := c.dev.Recv(c.fd, p, 0, c.deadline)
	if n < 0 {
		n = 0
	}
	return n, err
}

func (c *netdevConn) Write(p []byte) (int, error) {
	n, err := c.dev.Send(c.fd, p, 0, time.Time{})
	if n < 0 {
		n = 0
	}
	return n, err
}

func (c *netdevConn) SetReadDeadline(t time.Time) error {
	c.deadline = t
	return nil
}

// Config holds settings for a CoAP Client.
// Zero Timeout, Retries or BlockSize select the defaults.
type Config struct {
	Timeout        time.Duration
	Retries        int
	BlockSize      BlockSize
	NonConfirmable bool
}

// DefaultConfig returns a Config with RFC 7252 default timeout and retries and 512-byte Block2.
func DefaultConfig() Config {
	return Config{
		Timeout:   DefaultTimeout,
		Retries:   DefaultRetries,
		BlockSize: BlockSize512,
	}
}

// Validate checks that cfg has valid field values.
func (cfg Config) Validate() error {
	if cfg.Timeout < 0 || cfg.Retries < 0 || cfg.Retries > MaxRetries {
		return ErrInvalidConfig
	}
	if cfg.BlockSize > BlockSize512 {
		return ErrInvalidConfig
	}
	return nil
}

// Client sends CoAP requests over a connected UDP socket.
// A Client is not safe for concurrent use.
type Client struct {
	dev    netdev.Netdever
	cfg    Config
	eport  uint16
	mid    uint16
	rng    uint32
	seeded bool
	sepOK  bool
	sepMID uint16
	ndConn netdevConn
	txBuf  [txBufSize]byte
	rxBuf  [rxBufSize]byte
	ack    [headerSize]byte
}

// New returns a Client bound to dev and initialized with DefaultConfig.
// Pass nil if using GetConn/DoConn exclusively with an external Conn.
func New(dev netdev.Netdever) *Client {
	return &Client{
		dev: dev,
		cfg: DefaultConfig(),
	}
}

// Configure validates and applies cfg to the Client.
func (c *Client) Configure(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Retries == 0 {
		cfg.Retries = DefaultRetries
	}
	if cfg.BlockSize == BlockSizeDefault {
		cfg.BlockSize = BlockSize512
	}
	c.cfg = cfg
	return nil
}

// rand returns the next xorshift32 value. The seed also sets the initial
// MID, which RFC 7252 section 4.4 says should be randomized.
func (c *Client) rand() uint32 {
	if !c.seeded {
		c.seeded = true
		c.rng = hwSeed() ^ uint32(time.Now().UnixNano())
		if c.rng == 0 {
			c.rng = 0x9e3779b9
		}
		c.mid = uint16(c.rng >> 16)
	}
	x := c.rng
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	c.rng = x
	return x
}

func (c *Client) nextLocalPort() uint16 {
	if c.eport < ephemeralPortMin {
		c.eport = ephemeralPortMin + uint16(c.rand()&0x3fff)
	} else if c.eport == ephemeralPortMax {
		c.eport = ephemeralPortMin
	} else {
		c.eport++
	}
	return c.eport
}

// Get opens a UDP socket on the configured netdev to addr and downloads path into dst.
func (c *Client) Get(addr, path string, dst io.Writer) (Code, int64, error) {
	return c.Do(addr, GET, path, false, 0, nil, dst)
}

// GetConn downloads path over an existing datagram connection into dst.
func (c *Client) GetConn(conn Conn, path string, dst io.Writer) (Code, int64, error) {
	return c.DoConn(conn, GET, path, false, 0, nil, dst)
}

// Post opens a UDP socket on the configured netdev to addr and sends a POST request.
func (c *Client) Post(addr, path string, format ContentFormat, payload []byte, dst io.Writer) (Code, int64, error) {
	return c.Do(addr, POST, path, true, format, payload, dst)
}

// Put opens a UDP socket on the configured netdev to addr and sends a PUT request.
func (c *Client) Put(addr, path string, format ContentFormat, payload []byte, dst io.Writer) (Code, int64, error) {
	return c.Do(addr, PUT, path, true, format, payload, dst)
}

// Delete opens a UDP socket on the configured netdev to addr and sends a DELETE request.
func (c *Client) Delete(addr, path string, dst io.Writer) (Code, int64, error) {
	return c.Do(addr, DELETE, path, false, 0, nil, dst)
}

// Do opens a UDP socket on the configured netdev to addr and executes a CoAP request.
func (c *Client) Do(addr string, method Code, path string, hasFormat bool, format ContentFormat, payload []byte, dst io.Writer) (Code, int64, error) {
	if c.dev == nil {
		return 0, 0, ErrNoNetdev
	}
	raddr, err := resolveAddrPort(c.dev, addr)
	if err != nil {
		return 0, 0, err
	}
	fd, err := c.dev.Socket(netdev.AF_INET, netdev.SOCK_DGRAM, netdev.IPPROTO_UDP)
	if err != nil {
		return 0, 0, err
	}
	defer c.dev.Close(fd)

	laddr := netip.AddrPortFrom(netip.IPv4Unspecified(), c.nextLocalPort())
	if err := c.dev.Bind(fd, laddr); err != nil {
		return 0, 0, err
	}
	if err := c.dev.Connect(fd, "", raddr); err != nil {
		return 0, 0, err
	}
	c.ndConn = netdevConn{dev: c.dev, fd: fd}
	return c.DoConn(&c.ndConn, method, path, hasFormat, format, payload, dst)
}

// DoConn executes a CoAP request over an existing datagram connection.
// Block2 responses (RFC 7959) are reassembled into dst. For POST and PUT the
// request is repeated without payload for each further block (RFC 7959 section 2.7).
func (c *Client) DoConn(conn Conn, method Code, path string, hasFormat bool, format ContentFormat, payload []byte, dst io.Writer) (Code, int64, error) {
	if err := c.cfg.Validate(); err != nil {
		return 0, 0, err
	}
	timeout := c.cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	retries := c.cfg.Retries
	if retries == 0 {
		retries = DefaultRetries
	}
	szx := c.cfg.BlockSize.szx()

	var total int64
	var offset uint64
	var blockNum uint32
	useBlock2 := method == GET
	var etag [maxETagLen]byte
	var etagLen int
	hasETag := false

	for {
		var tok [4]byte
		binary.BigEndian.PutUint32(tok[:], c.rand())
		c.mid++
		mid := c.mid

		msgType := Confirmable
		if c.cfg.NonConfirmable {
			msgType = NonConfirmable
		}

		txLen, err := encodeRequest(
			c.txBuf[:], msgType, method, mid, tok[:],
			path, hasFormat, format, useBlock2, blockNum, szx, payload,
		)
		if err != nil {
			return 0, total, err
		}

		resp, err := c.exchange(conn, txLen, msgType, mid, tok[:], timeout, retries)
		if err != nil {
			return 0, total, err
		}

		if !resp.code.IsSuccess() {
			if len(resp.payload) > 0 && dst != nil {
				nw, _ := dst.Write(resp.payload)
				total += int64(nw)
			}
			return resp.code, total, StatusError{Code: resp.code}
		}

		if resp.hasBlock2 {
			// Block size must match the payload when M is set (RFC 7959 section 2.3).
			bsize := uint64(1) << (resp.block2SZX + 4)
			if (useBlock2 && resp.block2SZX > szx) ||
				uint64(resp.block2Num)*bsize != offset ||
				(resp.block2More && uint64(len(resp.payload)) != bsize) {
				return resp.code, total, ErrBlockMismatch
			}
			// Blocks must come from one representation (RFC 7959 section 2.4).
			if offset == 0 {
				hasETag = resp.hasETag
				etagLen = copy(etag[:], resp.etag[:resp.etagLen])
			} else if hasETag != resp.hasETag || !bytesEqual(etag[:etagLen], resp.etag[:resp.etagLen]) {
				return resp.code, total, ErrETagMismatch
			}
		} else if offset != 0 {
			return resp.code, total, ErrBlockMismatch
		}

		if len(resp.payload) > 0 && dst != nil {
			nw, err := dst.Write(resp.payload)
			total += int64(nw)
			if err != nil {
				return resp.code, total, err
			}
			if nw != len(resp.payload) {
				return resp.code, total, io.ErrShortWrite
			}
		}

		if !resp.hasBlock2 || !resp.block2More {
			return resp.code, total, nil
		}

		// Later requests use the size the server chose (RFC 7959 section 2.4).
		offset += uint64(len(resp.payload))
		if !useBlock2 || resp.block2SZX < szx {
			szx = resp.block2SZX
		}
		next := offset >> (szx + 4)
		if next > maxBlockNum {
			return resp.code, total, ErrBlockMismatch
		}
		blockNum = uint32(next)
		useBlock2 = true
		payload = nil
		hasFormat = false
	}
}

type decodedResp struct {
	msgType    Type
	code       Code
	mid        uint16
	token      []byte
	hasBlock2  bool
	block2Num  uint32
	block2More bool
	block2SZX  uint8
	hasETag    bool
	etagLen    uint8
	etag       [maxETagLen]byte
	payload    []byte
}

// initialWait picks a timeout in [timeout, 1.5*timeout] (RFC 7252 section 4.8).
func (c *Client) initialWait(timeout time.Duration) time.Duration {
	half := uint64(timeout / 2)
	return timeout + time.Duration((half>>16)*uint64(c.rand()&0xffff))
}

func (c *Client) exchange(conn Conn, txLen int, msgType Type, reqMID uint16, reqTok []byte, timeout time.Duration, retries int) (decodedResp, error) {
	if _, err := conn.Write(c.txBuf[:txLen]); err != nil {
		return decodedResp{}, err
	}

	wait := c.initialWait(timeout)
	deadline := time.Now().Add(wait)
	attempts := 0
	acked := false
	stray := 0
	maxStray := retries*4 + 4

	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return decodedResp{}, err
		}
		n, err := conn.Read(c.rxBuf[:])
		if err != nil {
			if !isTimeout(err) {
				return decodedResp{}, err
			}
			attempts++
			if attempts > retries || msgType == NonConfirmable {
				return decodedResp{}, ErrTimeout
			}
			if !acked {
				if _, err := conn.Write(c.txBuf[:txLen]); err != nil {
					return decodedResp{}, err
				}
			}
			if next := wait * 2; next > wait {
				wait = next
			}
			deadline = time.Now().Add(wait)
			continue
		}
		if n >= len(c.rxBuf) {
			return decodedResp{}, ErrPacketTooBig
		}

		match := false
		resp, err := decodeResponse(c.rxBuf[:n])
		if err != nil {
			// Reject malformed CON messages with RST (RFC 7252 section 4.2).
			if n >= headerSize && c.rxBuf[0]>>6 == coapVersion && Type((c.rxBuf[0]>>4)&0x03) == Confirmable {
				if err := c.sendEmpty(conn, Reset, binary.BigEndian.Uint16(c.rxBuf[2:4])); err != nil {
					return decodedResp{}, err
				}
			}
		} else {
			isReq := resp.code != Empty && resp.code.Class() == 0
			tokOK := bytesEqual(resp.token, reqTok)
			switch resp.msgType {
			case Reset:
				if resp.mid == reqMID && resp.code == Empty {
					return decodedResp{}, ErrReset
				}
			case Acknowledgement:
				if resp.mid != reqMID || msgType != Confirmable || isReq {
					break
				}
				if resp.code == Empty {
					if !acked {
						acked = true
						continue
					}
					break
				}
				match = tokOK
			case Confirmable:
				// ACK a matching separate response and its duplicates, else RST (RFC 7252 sections 4.2 and 4.5).
				typ := Reset
				if !isReq && resp.code != Empty && (tokOK || (c.sepOK && resp.mid == c.sepMID)) {
					typ = Acknowledgement
				}
				if err := c.sendEmpty(conn, typ, resp.mid); err != nil {
					return decodedResp{}, err
				}
				if typ == Acknowledgement && tokOK {
					c.sepOK = true
					c.sepMID = resp.mid
					match = true
				}
			case NonConfirmable:
				match = tokOK && !isReq && resp.code != Empty
			}
		}
		if match {
			return resp, nil
		}
		stray++
		if stray > maxStray {
			return decodedResp{}, ErrStray
		}
	}
}

func (c *Client) sendEmpty(conn Conn, typ Type, mid uint16) error {
	c.ack[0] = (coapVersion << 6) | (uint8(typ) << 4)
	c.ack[1] = uint8(Empty)
	binary.BigEndian.PutUint16(c.ack[2:4], mid)
	_, err := conn.Write(c.ack[:])
	return err
}

// resolveAddrPort returns an IPv4 address and nonzero port since Do opens an AF_INET socket.
func resolveAddrPort(dev netdev.Netdever, addr string) (netip.AddrPort, error) {
	var ip netip.Addr
	var port uint16
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		ip, port = ap.Addr(), ap.Port()
	} else {
		host, p, ok := splitHostPort(addr)
		if !ok || len(host) == 0 {
			return netip.AddrPort{}, ErrInvalidAddr
		}
		ip, err = dev.GetHostByName(host)
		if err != nil {
			return netip.AddrPort{}, err
		}
		port = p
	}
	ip = ip.Unmap()
	if !ip.Is4() || port == 0 {
		return netip.AddrPort{}, ErrInvalidAddr
	}
	return netip.AddrPortFrom(ip, port), nil
}

func splitHostPort(addr string) (string, uint16, bool) {
	colon := -1
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			colon = i
			break
		}
	}
	if colon < 0 || colon+1 >= len(addr) {
		return "", 0, false
	}
	var port uint32
	for i := colon + 1; i < len(addr); i++ {
		c := addr[i]
		if c < '0' || c > '9' {
			return "", 0, false
		}
		port = port*10 + uint32(c-'0')
		if port > 65535 {
			return "", 0, false
		}
	}
	return addr[:colon], uint16(port), true
}

func encodeRequest(
	dst []byte,
	msgType Type,
	method Code,
	mid uint16,
	token []byte,
	path string,
	hasFormat bool,
	format ContentFormat,
	hasBlock2 bool,
	blockNum uint32,
	szx uint8,
	payload []byte,
) (int, error) {
	if len(token) > maxTokenLen {
		return 0, ErrInvalidPacket
	}
	if len(dst) < headerSize+len(token) {
		return 0, ErrPacketTooBig
	}
	dst[0] = (coapVersion << 6) | (uint8(msgType) << 4) | uint8(len(token))
	dst[1] = uint8(method)
	binary.BigEndian.PutUint16(dst[2:4], mid)
	pos := headerSize + copy(dst[headerSize:], token)

	var prevOpt uint16

	uriPath, uriQuery := splitQuery(path)

	// One Uri-Path per segment, keeping empty ones (RFC 7252 section 6.4 step 8).
	if len(uriPath) > 0 && uriPath[0] == '/' {
		uriPath = uriPath[1:]
	}
	for more := len(uriPath) > 0; more; {
		var seg string
		seg, uriPath, more = nextSegment(uriPath, '/')
		var err error
		pos, err = appendOptionEscaped(dst, pos, optUriPath-prevOpt, seg)
		if err != nil {
			return 0, err
		}
		prevOpt = optUriPath
	}

	if hasFormat {
		var err error
		pos, err = appendOptionUint(dst, pos, optContentFormat-prevOpt, uint32(format))
		if err != nil {
			return 0, err
		}
		prevOpt = optContentFormat
	}

	// One Uri-Query per argument (RFC 7252 section 6.4 step 9).
	for more := len(uriQuery) > 0; more; {
		var q string
		q, uriQuery, more = nextSegment(uriQuery, '&')
		var err error
		pos, err = appendOptionEscaped(dst, pos, optUriQuery-prevOpt, q)
		if err != nil {
			return 0, err
		}
		prevOpt = optUriQuery
	}

	// Block2 value is NUM, M and SZX packed as in RFC 7959 section 2.2.
	if hasBlock2 {
		val := (blockNum << 4) | uint32(szx&0x07)
		var err error
		pos, err = appendOptionUint(dst, pos, optBlock2-prevOpt, val)
		if err != nil {
			return 0, err
		}
		prevOpt = optBlock2
	}

	if len(payload) > 0 {
		if pos+1+len(payload) > len(dst) {
			return 0, ErrPacketTooBig
		}
		dst[pos] = payloadMarker
		pos++
		pos += copy(dst[pos:], payload)
	}

	return pos, nil
}

func decodeResponse(pkt []byte) (decodedResp, error) {
	if len(pkt) < headerSize {
		return decodedResp{}, ErrInvalidPacket
	}
	ver := pkt[0] >> 6
	tkl := int(pkt[0] & 0x0f)
	if ver != coapVersion || tkl > maxTokenLen || headerSize+tkl > len(pkt) {
		return decodedResp{}, ErrInvalidPacket
	}

	resp := decodedResp{
		msgType: Type((pkt[0] >> 4) & 0x03),
		code:    Code(pkt[1]),
		mid:     binary.BigEndian.Uint16(pkt[2:4]),
		token:   pkt[headerSize : headerSize+tkl],
	}

	// Empty messages carry nothing after the MID (RFC 7252 section 4.1).
	if resp.code == Empty && len(pkt) != headerSize {
		return decodedResp{}, ErrInvalidPacket
	}
	// Classes 1, 6 and 7 are reserved (RFC 7252 section 4.2).
	if cl := resp.code.Class(); cl == 1 || cl == 6 || cl == 7 {
		return decodedResp{}, ErrInvalidPacket
	}

	pos := headerSize + tkl
	var optNum uint32
	for pos < len(pkt) {
		if pkt[pos] == payloadMarker {
			pos++
			if pos >= len(pkt) {
				return decodedResp{}, ErrInvalidPacket
			}
			resp.payload = pkt[pos:]
			return resp, nil
		}
		deltaNibble := pkt[pos] >> 4
		lenNibble := pkt[pos] & 0x0f
		pos++

		delta, nextPos, err := decodeExtNibble(pkt, pos, deltaNibble)
		if err != nil {
			return decodedResp{}, err
		}
		pos = nextPos

		optLen, nextPos, err := decodeExtNibble(pkt, pos, lenNibble)
		if err != nil {
			return decodedResp{}, err
		}
		pos = nextPos

		if optLen > uint32(len(pkt)-pos) {
			return decodedResp{}, ErrInvalidPacket
		}
		optNum += delta
		if optNum > 0xffff {
			return decodedResp{}, ErrInvalidPacket
		}
		optVal := pkt[pos : pos+int(optLen)]
		pos += int(optLen)

		switch uint16(optNum) {
		case optBlock2:
			// Block2 is 0 to 3 bytes and SZX 7 is reserved (RFC 7959 section 2.2).
			if len(optVal) > 3 {
				return decodedResp{}, ErrInvalidPacket
			}
			v := decodeUint(optVal)
			if v&0x07 == 7 {
				return decodedResp{}, ErrInvalidPacket
			}
			resp.hasBlock2 = true
			resp.block2Num = v >> 4
			resp.block2More = (v & 0x08) != 0
			resp.block2SZX = uint8(v & 0x07)
		case optETag:
			// ETag is 1 to 8 bytes (RFC 7252 section 5.10.6).
			if len(optVal) == 0 || len(optVal) > maxETagLen {
				return decodedResp{}, ErrInvalidPacket
			}
			resp.hasETag = true
			resp.etagLen = uint8(copy(resp.etag[:], optVal))
		}
	}

	return resp, nil
}

// appendOptionEscaped appends a string option after percent decoding val (RFC 3986 section 2.1).
func appendOptionEscaped(dst []byte, pos int, delta uint16, val string) (int, error) {
	n := 0
	for i := 0; i < len(val); i++ {
		if val[i] == '%' {
			if i+2 >= len(val) || unhex(val[i+1]) < 0 || unhex(val[i+2]) < 0 {
				return 0, ErrInvalidPath
			}
			i += 2
		}
		n++
	}
	// Uri-Path and Uri-Query values are at most 255 bytes (RFC 7252 section 5.10).
	if n > maxOptLen {
		return 0, ErrInvalidPath
	}
	pos, err := appendOptionHeader(dst, pos, delta, uint16(n))
	if err != nil {
		return 0, err
	}
	if pos+n > len(dst) {
		return 0, ErrPacketTooBig
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if b == '%' {
			b = byte(unhex(val[i+1])<<4 | unhex(val[i+2]))
			i += 2
		}
		dst[pos] = b
		pos++
	}
	return pos, nil
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func appendOptionUint(dst []byte, pos int, delta uint16, val uint32) (int, error) {
	var tmp [4]byte
	n := encodeUint(tmp[:], val)
	pos, err := appendOptionHeader(dst, pos, delta, uint16(n))
	if err != nil {
		return 0, err
	}
	if pos+n > len(dst) {
		return 0, ErrPacketTooBig
	}
	pos += copy(dst[pos:], tmp[:n])
	return pos, nil
}

func appendOptionHeader(dst []byte, pos int, delta, length uint16) (int, error) {
	dNibble, dExt := optNibble(delta)
	lNibble, lExt := optNibble(length)
	if pos+1+dExt+lExt > len(dst) {
		return 0, ErrPacketTooBig
	}
	dst[pos] = (dNibble << 4) | lNibble
	pos++
	pos = putOptExt(dst, pos, delta, dExt)
	pos = putOptExt(dst, pos, length, lExt)
	return pos, nil
}

func optNibble(v uint16) (byte, int) {
	switch {
	case v < 13:
		return byte(v), 0
	case v < 269:
		return 13, 1
	default:
		return 14, 2
	}
}

func putOptExt(dst []byte, pos int, v uint16, ext int) int {
	switch ext {
	case 1:
		dst[pos] = byte(v - 13)
		return pos + 1
	case 2:
		binary.BigEndian.PutUint16(dst[pos:pos+2], v-269)
		return pos + 2
	default:
		return pos
	}
}

func decodeExtNibble(pkt []byte, pos int, nibble byte) (uint32, int, error) {
	switch nibble {
	case 13:
		if pos+1 > len(pkt) {
			return 0, 0, ErrInvalidPacket
		}
		return uint32(pkt[pos]) + 13, pos + 1, nil
	case 14:
		if pos+2 > len(pkt) {
			return 0, 0, ErrInvalidPacket
		}
		return uint32(binary.BigEndian.Uint16(pkt[pos:pos+2])) + 269, pos + 2, nil
	case 15:
		// Nibble 15 is reserved (RFC 7252 section 3.1).
		return 0, 0, ErrInvalidPacket
	default:
		return uint32(nibble), pos, nil
	}
}

func encodeUint(dst []byte, v uint32) int {
	switch {
	case v == 0:
		return 0
	case v <= 0xff:
		dst[0] = byte(v)
		return 1
	case v <= 0xffff:
		dst[0] = byte(v >> 8)
		dst[1] = byte(v)
		return 2
	case v <= 0xffffff:
		dst[0] = byte(v >> 16)
		dst[1] = byte(v >> 8)
		dst[2] = byte(v)
		return 3
	default:
		binary.BigEndian.PutUint32(dst[0:4], v)
		return 4
	}
}

func decodeUint(b []byte) uint32 {
	var v uint32
	for _, c := range b {
		v = (v << 8) | uint32(c)
	}
	return v
}

func splitQuery(path string) (string, string) {
	for i := 0; i < len(path); i++ {
		if path[i] == '?' {
			return path[:i], path[i+1:]
		}
	}
	return path, ""
}

// nextSegment splits s at the first sep and reports whether sep was found.
func nextSegment(s string, sep byte) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isTimeout(err error) bool {
	type timeouter interface {
		Timeout() bool
	}
	type unwrapper interface {
		Unwrap() error
	}
	for err != nil {
		if t, ok := err.(timeouter); ok && t.Timeout() {
			return true
		}
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
