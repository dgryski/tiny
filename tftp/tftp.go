// Package tftp implements a minimal TFTP client (RFC 1350).
// It uses a connected UDP socket and requires a single-port TFTP server.
package tftp

import (
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"time"

	"tinygo.org/x/drivers/netdev"
)

const (
	// Standard TFTP data block size from RFC 1350 section 5.
	BlockSize      = 512
	DefaultTimeout = 5 * time.Second
	DefaultRetries = 5

	headerSize    = 4
	maxPacketSize = headerSize + BlockSize

	// IANA dynamic port range from RFC 6335 section 6.
	ephemeralPortMin uint16 = 49152
	ephemeralPortMax uint16 = 65535

	opRRQ   uint16 = 1
	opDATA  uint16 = 3
	opACK   uint16 = 4
	opERROR uint16 = 5
)

// Mode selects the TFTP transfer mode from RFC 1350 section 5.
type Mode uint8

const (
	ModeOctet Mode = iota
	ModeNetascii
)

func (m Mode) String() string {
	switch m {
	case ModeOctet:
		return "octet"
	case ModeNetascii:
		return "netascii"
	default:
		return ""
	}
}

// ErrorCode is a TFTP error code from RFC 1350 appendix I.
type ErrorCode uint16

const (
	ErrCodeUndefined         ErrorCode = 0
	ErrCodeNotFound          ErrorCode = 1
	ErrCodeAccessViolation   ErrorCode = 2
	ErrCodeDiskFull          ErrorCode = 3
	ErrCodeIllegalOperation  ErrorCode = 4
	ErrCodeUnknownTransferID ErrorCode = 5
	ErrCodeFileExists        ErrorCode = 6
	ErrCodeNoSuchUser        ErrorCode = 7
)

func (c ErrorCode) String() string {
	switch c {
	case ErrCodeUndefined:
		return "not defined"
	case ErrCodeNotFound:
		return "file not found"
	case ErrCodeAccessViolation:
		return "access violation"
	case ErrCodeDiskFull:
		return "disk full or allocation exceeded"
	case ErrCodeIllegalOperation:
		return "illegal TFTP operation"
	case ErrCodeUnknownTransferID:
		return "unknown transfer ID"
	case ErrCodeFileExists:
		return "file already exists"
	case ErrCodeNoSuchUser:
		return "no such user"
	default:
		return "unknown error"
	}
}

var (
	ErrInvalidAddr     = errors.New("tftp: invalid address")
	ErrInvalidConfig   = errors.New("tftp: invalid config")
	ErrInvalidFilename = errors.New("tftp: invalid filename")
	ErrNoNetdev        = errors.New("tftp: no netdev configured")
	ErrTimeout         = errors.New("tftp: timeout")
)

// ServerError is an error returned by the TFTP server in an ERROR packet.
type ServerError struct {
	Code    ErrorCode
	Message string
}

func (e *ServerError) Error() string {
	if e.Message != "" {
		return "tftp: " + e.Code.String() + ": " + e.Message
	}
	return "tftp: " + e.Code.String()
}

// Config holds settings for a TFTP Client.
type Config struct {
	// Timeout is the wait for each packet. Zero means DefaultTimeout.
	Timeout time.Duration
	// Retries bounds timeouts and ignored packets per block. Zero means DefaultRetries.
	Retries int
	// Mode is the transfer mode. ModeNetascii converts CR LF to LF and CR NUL to CR.
	Mode Mode
}

// DefaultConfig returns a Config with default timeout, retries, and octet mode.
func DefaultConfig() Config {
	return Config{
		Timeout: DefaultTimeout,
		Retries: DefaultRetries,
		Mode:    ModeOctet,
	}
}

// Validate checks that cfg has valid field values.
func (cfg Config) Validate() error {
	if cfg.Timeout < 0 || cfg.Retries < 0 {
		return ErrInvalidConfig
	}
	if cfg.Mode != ModeOctet && cfg.Mode != ModeNetascii {
		return ErrInvalidConfig
	}
	return nil
}

// Conn is the minimal datagram connection interface used by GetConn.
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

// Client downloads files from a single-port TFTP server.
// It is not safe for concurrent use.
type Client struct {
	dev    netdev.Netdever
	cfg    Config
	eport  uint16
	ndConn netdevConn
	buf    [maxPacketSize]byte
	ack    [headerSize]byte
}

// New returns a Client bound to dev and initialized with DefaultConfig.
// Pass nil if using GetConn exclusively with an external Conn.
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
	c.cfg = cfg
	return nil
}

func (c *Client) nextLocalPort() uint16 {
	if c.eport < ephemeralPortMin {
		c.eport = ephemeralPortMin + uint16(portSeed()&0x3fff)
	} else if c.eport == ephemeralPortMax {
		c.eport = ephemeralPortMin
	} else {
		c.eport++
	}
	return c.eport
}

// portSeed folds the clock so coarse tick resolution still varies the low bits.
func portSeed() uint64 {
	v := uint64(time.Now().UnixNano())
	v ^= v >> 13
	v ^= v >> 29
	return v
}

// Get opens a UDP socket on the configured netdev to addr ("host:port")
// and downloads filename into dst.
func (c *Client) Get(addr, filename string, dst io.Writer) (int64, error) {
	if c.dev == nil {
		return 0, ErrNoNetdev
	}
	raddr, err := resolveAddrPort(c.dev, addr)
	if err != nil {
		return 0, err
	}
	fd, err := c.dev.Socket(netdev.AF_INET, netdev.SOCK_DGRAM, netdev.IPPROTO_UDP)
	if err != nil {
		return 0, err
	}
	defer c.dev.Close(fd)

	laddr := netip.AddrPortFrom(netip.IPv4Unspecified(), c.nextLocalPort())
	if err := c.dev.Bind(fd, laddr); err != nil {
		return 0, err
	}
	if err := c.dev.Connect(fd, "", raddr); err != nil {
		return 0, err
	}
	c.ndConn = netdevConn{dev: c.dev, fd: fd}
	return c.GetConn(&c.ndConn, filename, dst)
}

// GetConn downloads filename over an existing datagram connection into dst.
func (c *Client) GetConn(conn Conn, filename string, dst io.Writer) (int64, error) {
	if err := c.cfg.Validate(); err != nil {
		return 0, err
	}
	timeout := c.cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	retries := c.cfg.Retries
	if retries == 0 {
		retries = DefaultRetries
	}
	mode := c.cfg.Mode.String()

	rrqLen, err := encodeRRQ(c.buf[:], filename, mode)
	if err != nil {
		return 0, err
	}
	if _, err := conn.Write(c.buf[:rrqLen]); err != nil {
		return 0, err
	}

	expected := uint16(1)
	received := false
	pendingCR := false
	attempts := 0
	var total int64

	for {
		if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			return total, err
		}
		n, err := conn.Read(c.buf[:])
		if err != nil {
			if !isTimeout(err) {
				return total, err
			}
			attempts++
			if attempts > retries {
				return total, ErrTimeout
			}
			if !received {
				rrqLen, _ = encodeRRQ(c.buf[:], filename, mode)
				if _, err := conn.Write(c.buf[:rrqLen]); err != nil {
					return total, err
				}
			} else {
				if err := c.sendACK(conn, expected-1); err != nil {
					return total, err
				}
			}
			continue
		}

		op := uint16(0)
		if n >= headerSize {
			op = binary.BigEndian.Uint16(c.buf[0:2])
		}
		switch op {
		case opERROR:
			code := ErrorCode(binary.BigEndian.Uint16(c.buf[2:4]))
			msgBytes := c.buf[headerSize:n]
			if i := indexZero(msgBytes); i >= 0 {
				msgBytes = msgBytes[:i]
			}
			return total, &ServerError{
				Code:    code,
				Message: string(msgBytes),
			}

		case opDATA:
			blk := binary.BigEndian.Uint16(c.buf[2:4])
			if blk != expected {
				attempts++
				if attempts > retries {
					return total, ErrTimeout
				}
				if received && blk == expected-1 {
					if err := c.sendACK(conn, blk); err != nil {
						return total, err
					}
				}
				continue
			}
			last := n-headerSize < BlockSize
			start, end := headerSize, n
			if c.cfg.Mode == ModeNetascii {
				start, end, pendingCR = decodeNetascii(c.buf[:], n, pendingCR, last)
			}
			if data := c.buf[start:end]; len(data) > 0 {
				nw, err := dst.Write(data)
				total += int64(nw)
				if err == nil && nw != len(data) {
					err = io.ErrShortWrite
				}
				if err != nil {
					c.sendError(conn, ErrCodeUndefined, "write failed")
					return total, err
				}
			}
			if err := c.sendACK(conn, blk); err != nil {
				return total, err
			}
			if last {
				return total, nil
			}
			expected++
			received = true
			attempts = 0

		default:
			// Ignore short and unknown packets but bound how many we accept.
			attempts++
			if attempts > retries {
				return total, ErrTimeout
			}
		}
	}
}

// decodeNetascii translates the DATA payload in buf[headerSize:n] in place.
// It returns the output range and whether a CR ends the block (RFC 1350 section 5, RFC 854 NVT).
func decodeNetascii(buf []byte, n int, pendingCR, last bool) (start, end int, cr bool) {
	start = headerSize
	w, i := headerSize, headerSize
	if pendingCR {
		switch {
		case i < n && buf[i] == '\n':
			buf[w] = '\n'
			i++
		case i < n && buf[i] == 0:
			buf[w] = '\r'
			i++
		default:
			// The header byte before the payload is free to hold the carried CR.
			start--
			buf[start] = '\r'
			w--
		}
		w++
	}
	for i < n {
		ch := buf[i]
		i++
		if ch == '\r' {
			if i == n {
				if !last {
					return start, w, true
				}
			} else if buf[i] == '\n' {
				ch = '\n'
				i++
			} else if buf[i] == 0 {
				i++
			}
		}
		buf[w] = ch
		w++
	}
	return start, w, false
}

func (c *Client) sendError(conn Conn, code ErrorCode, msg string) {
	binary.BigEndian.PutUint16(c.buf[0:2], opERROR)
	binary.BigEndian.PutUint16(c.buf[2:4], uint16(code))
	n := headerSize + copy(c.buf[headerSize:len(c.buf)-1], msg)
	c.buf[n] = 0
	conn.Write(c.buf[:n+1])
}

func (c *Client) sendACK(conn Conn, block uint16) error {
	binary.BigEndian.PutUint16(c.ack[0:2], opACK)
	binary.BigEndian.PutUint16(c.ack[2:4], block)
	_, err := conn.Write(c.ack[:])
	return err
}

func resolveAddrPort(dev netdev.Netdever, addr string) (netip.AddrPort, error) {
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		return checkAddrPort(ap)
	}
	host, port, ok := splitHostPort(addr)
	if !ok || len(host) == 0 {
		return netip.AddrPort{}, ErrInvalidAddr
	}
	ip, err := dev.GetHostByName(host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	return checkAddrPort(netip.AddrPortFrom(ip, port))
}

// checkAddrPort accepts only IPv4 since Get opens an AF_INET socket.
func checkAddrPort(ap netip.AddrPort) (netip.AddrPort, error) {
	ip := ap.Addr().Unmap()
	if !ip.Is4() || ip.IsUnspecified() || ap.Port() == 0 {
		return netip.AddrPort{}, ErrInvalidAddr
	}
	return netip.AddrPortFrom(ip, ap.Port()), nil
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

func encodeRRQ(dst []byte, filename, mode string) (int, error) {
	if len(filename) == 0 || hasZero(filename) || len(mode) == 0 {
		return 0, ErrInvalidFilename
	}
	n := 2 + len(filename) + 1 + len(mode) + 1
	if n > len(dst) {
		return 0, ErrInvalidFilename
	}
	binary.BigEndian.PutUint16(dst[0:2], opRRQ)
	i := 2
	i += copy(dst[i:], filename)
	dst[i] = 0
	i++
	i += copy(dst[i:], mode)
	dst[i] = 0
	return i + 1, nil
}

func hasZero(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return true
		}
	}
	return false
}

func indexZero(b []byte) int {
	for i, c := range b {
		if c == 0 {
			return i
		}
	}
	return -1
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
