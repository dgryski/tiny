package tftp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"tinygo.org/x/drivers/netdev"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

type mockPacket struct {
	data []byte
	err  error
}

type mockConn struct {
	reads  []mockPacket
	writes [][]byte
}

func (m *mockConn) Read(b []byte) (int, error) {
	if len(m.reads) == 0 {
		return 0, timeoutErr{}
	}
	pkt := m.reads[0]
	m.reads = m.reads[1:]
	if pkt.err != nil {
		return 0, pkt.err
	}
	return copy(b, pkt.data), nil
}

func (m *mockConn) Write(b []byte) (int, error) {
	cp := make([]byte, len(b))
	copy(cp, b)
	m.writes = append(m.writes, cp)
	return len(b), nil
}

func (m *mockConn) Close() error                       { return nil }
func (m *mockConn) LocalAddr() net.Addr                { return nil }
func (m *mockConn) RemoteAddr() net.Addr               { return nil }
func (m *mockConn) SetDeadline(t time.Time) error      { return nil }
func (m *mockConn) SetReadDeadline(t time.Time) error  { return nil }
func (m *mockConn) SetWriteDeadline(t time.Time) error { return nil }

func makeData(block uint16, payload []byte) []byte {
	pkt := make([]byte, headerSize+len(payload))
	binary.BigEndian.PutUint16(pkt[0:2], opDATA)
	binary.BigEndian.PutUint16(pkt[2:4], block)
	copy(pkt[headerSize:], payload)
	return pkt
}

func makeError(code ErrorCode, msg string) []byte {
	pkt := make([]byte, headerSize+len(msg)+1)
	binary.BigEndian.PutUint16(pkt[0:2], opERROR)
	binary.BigEndian.PutUint16(pkt[2:4], uint16(code))
	copy(pkt[headerSize:], msg)
	return pkt
}

func makeACK(block uint16) []byte {
	pkt := make([]byte, 4)
	binary.BigEndian.PutUint16(pkt[0:2], opACK)
	binary.BigEndian.PutUint16(pkt[2:4], block)
	return pkt
}

func TestGetSmallFile(t *testing.T) {
	want := []byte("host=example\nport=8080\n")
	conn := &mockConn{
		reads: []mockPacket{
			{data: makeData(1, want)},
		},
	}

	var c Client
	var out bytes.Buffer
	n, err := c.GetConn(conn, "config.txt", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if n != int64(len(want)) {
		t.Fatalf("got %d bytes, want %d", n, len(want))
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("got %q, want %q", out.Bytes(), want)
	}
	if len(conn.writes) != 2 {
		t.Fatalf("got %d writes, want 2", len(conn.writes))
	}
	wantRRQ := []byte{0, 1, 'c', 'o', 'n', 'f', 'i', 'g', '.', 't', 'x', 't', 0, 'o', 'c', 't', 'e', 't', 0}
	if !bytes.Equal(conn.writes[0], wantRRQ) {
		t.Fatalf("RRQ mismatch: got %x, want %x", conn.writes[0], wantRRQ)
	}
	if !bytes.Equal(conn.writes[1], makeACK(1)) {
		t.Fatalf("ACK mismatch: got %x, want %x", conn.writes[1], makeACK(1))
	}
}

func TestGetMultiBlockAndExactMultiple(t *testing.T) {
	block1 := bytes.Repeat([]byte("A"), BlockSize)
	block2 := bytes.Repeat([]byte("B"), BlockSize)
	conn := &mockConn{
		reads: []mockPacket{
			{data: makeData(1, block1)},
			{data: makeData(2, block2)},
			{data: makeData(3, nil)},
		},
	}

	c := New(nil)
	var out bytes.Buffer
	n, err := c.GetConn(conn, "exact.bin", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	want := append(append([]byte{}, block1...), block2...)
	if n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("got %d bytes, want %d", n, len(want))
	}
	if len(conn.writes) != 4 {
		t.Fatalf("got %d writes, want 4", len(conn.writes))
	}
	for i := uint16(1); i <= 3; i++ {
		if !bytes.Equal(conn.writes[i], makeACK(i)) {
			t.Fatalf("ACK %d mismatch: got %x", i, conn.writes[i])
		}
	}
}

func TestGetRetriesAndDuplicateData(t *testing.T) {
	block1 := bytes.Repeat([]byte("X"), BlockSize)
	block2 := []byte("tail")
	conn := &mockConn{
		reads: []mockPacket{
			{err: timeoutErr{}},
			{data: makeData(1, block1)},
			{data: makeData(1, block1)},
			{err: timeoutErr{}},
			{data: makeData(2, block2)},
		},
	}

	var c Client
	if err := c.Configure(Config{Timeout: 10 * time.Millisecond, Retries: 3}); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	var out bytes.Buffer
	n, err := c.GetConn(conn, "retry.txt", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	want := append(append([]byte{}, block1...), block2...)
	if n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("data mismatch: got %d bytes, want %d", n, len(want))
	}
	// Writes: RRQ, retry RRQ, ACK 1, dup ACK 1, timeout ACK 1, ACK 2.
	if len(conn.writes) != 6 {
		t.Fatalf("got %d writes, want 6", len(conn.writes))
	}
	if !bytes.Equal(conn.writes[0], conn.writes[1]) {
		t.Fatalf("expected RRQ retransmit")
	}
	if !bytes.Equal(conn.writes[3], makeACK(1)) || !bytes.Equal(conn.writes[4], makeACK(1)) {
		t.Fatalf("expected ACK 1 retransmit")
	}
	if !bytes.Equal(conn.writes[5], makeACK(2)) {
		t.Fatalf("expected ACK 2")
	}
}

func TestGetServerError(t *testing.T) {
	conn := &mockConn{
		reads: []mockPacket{
			{data: makeError(ErrCodeNotFound, "missing")},
		},
	}

	var c Client
	var out bytes.Buffer
	_, err := c.GetConn(conn, "missing.txt", &out)
	var srvErr *ServerError
	if !errors.As(err, &srvErr) {
		t.Fatalf("expected *ServerError, got %v", err)
	}
	if srvErr.Code != ErrCodeNotFound || srvErr.Message != "missing" {
		t.Fatalf("unexpected server error: %+v", srvErr)
	}
	if srvErr.Error() != "tftp: file not found: missing" {
		t.Fatalf("unexpected error string: %q", srvErr.Error())
	}
}

func TestGetTimeoutExceeded(t *testing.T) {
	conn := &mockConn{}
	var c Client
	if err := c.Configure(Config{Timeout: 10 * time.Millisecond, Retries: 2}); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	var out bytes.Buffer
	_, err := c.GetConn(conn, "config.txt", &out)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if len(conn.writes) != 3 {
		t.Fatalf("expected 3 RRQ attempts, got %d", len(conn.writes))
	}
}

func TestGetInvalidFilename(t *testing.T) {
	conn := &mockConn{}
	var c Client
	var out bytes.Buffer
	for _, name := range []string{"", "bad\x00name"} {
		if _, err := c.GetConn(conn, name, &out); !errors.Is(err, ErrInvalidFilename) {
			t.Fatalf("name %q: expected ErrInvalidFilename, got %v", name, err)
		}
	}
}

func TestConfigureValidation(t *testing.T) {
	var c Client
	for _, cfg := range []Config{
		{Timeout: -time.Second},
		{Retries: -1},
		{Mode: Mode(99)},
	} {
		if err := c.Configure(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("cfg %+v: expected ErrInvalidConfig, got %v", cfg, err)
		}
	}
	if err := c.Configure(Config{Mode: ModeNetascii}); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
}

type mockNetdev struct {
	conn    *mockConn
	bound   netip.AddrPort
	remote  netip.AddrPort
	closed  bool
	hostIP  netip.Addr
	hostErr error
	recvN   int
	recvErr error
}

func (m *mockNetdev) GetHostByName(name string) (netip.Addr, error) {
	if m.hostErr != nil {
		return netip.Addr{}, m.hostErr
	}
	if m.hostIP.IsValid() {
		return m.hostIP, nil
	}
	return netip.MustParseAddr("127.0.0.1"), nil
}
func (m *mockNetdev) Addr() (netip.Addr, error)                       { return netip.MustParseAddr("127.0.0.1"), nil }
func (m *mockNetdev) Socket(domain, stype, protocol int) (int, error) { return 1, nil }
func (m *mockNetdev) Bind(sockfd int, ip netip.AddrPort) error        { m.bound = ip; return nil }
func (m *mockNetdev) Connect(sockfd int, h string, ip netip.AddrPort) error {
	m.remote = ip
	return nil
}
func (m *mockNetdev) Listen(sockfd, backlog int) error { return netdev.ErrNotSupported }
func (m *mockNetdev) Accept(sockfd int) (int, netip.AddrPort, error) {
	return -1, netip.AddrPort{}, netdev.ErrNotSupported
}
func (m *mockNetdev) Send(sockfd int, buf []byte, flags int, d time.Time) (int, error) {
	return m.conn.Write(buf)
}
func (m *mockNetdev) Recv(sockfd int, buf []byte, flags int, d time.Time) (int, error) {
	if m.recvErr != nil {
		return m.recvN, m.recvErr
	}
	return m.conn.Read(buf)
}
func (m *mockNetdev) Close(sockfd int) error                      { m.closed = true; return nil }
func (m *mockNetdev) SetSockOpt(int, int, int, interface{}) error { return netdev.ErrNotSupported }

func TestGetViaNetdev(t *testing.T) {
	want := []byte("netdev ok")
	md := &mockNetdev{
		conn: &mockConn{
			reads: []mockPacket{{data: makeData(1, want)}},
		},
	}
	c := New(md)
	var out bytes.Buffer
	n, err := c.Get("10.0.0.4:6969", "config.txt", &out)
	if err != nil || n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("Get failed: n=%d err=%v body=%q", n, err, out.Bytes())
	}
	if !md.closed || md.remote != netip.MustParseAddrPort("10.0.0.4:6969") || md.bound.Port() < ephemeralPortMin {
		t.Fatalf("unexpected netdev state: closed=%v remote=%v bound=%v", md.closed, md.remote, md.bound)
	}
}

func TestGetIgnoresStrayPackets(t *testing.T) {
	block1 := bytes.Repeat([]byte("A"), BlockSize)
	conn := &mockConn{
		reads: []mockPacket{
			{data: []byte{0, 3}},
			{data: makeACK(0)},
			{data: makeData(1, block1)},
			{data: []byte{0, 3, 0}},
			{data: []byte{0, 9, 0, 2, 'x'}},
			{data: []byte{0, 1, 'f', 0, 'o', 'c', 't', 'e', 't', 0}},
			{data: makeData(2, []byte("tail"))},
		},
	}
	var out bytes.Buffer
	n, err := New(nil).GetConn(conn, "f", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if n != BlockSize+4 || out.Len() != BlockSize+4 {
		t.Fatalf("got n=%d len=%d, want %d", n, out.Len(), BlockSize+4)
	}
	if len(conn.writes) != 3 || !bytes.Equal(conn.writes[1], makeACK(1)) || !bytes.Equal(conn.writes[2], makeACK(2)) {
		t.Fatalf("unexpected writes: %x", conn.writes)
	}
}

func TestGetStrayPacketsBounded(t *testing.T) {
	conn := &mockConn{
		reads: []mockPacket{
			{data: []byte{0}},
			{data: makeACK(0)},
			{data: makeData(7, nil)},
			{data: makeData(1, []byte("late"))},
		},
	}
	var c Client
	if err := c.Configure(Config{Retries: 2}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := c.GetConn(conn, "f", &out); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if out.Len() != 0 || len(conn.writes) != 1 {
		t.Fatalf("unexpected out=%q writes=%x", out.Bytes(), conn.writes)
	}
}

// wrapConn serves full blocks then a short tail, one block per ACK.
type wrapConn struct {
	full    int
	sent    int
	lastACK uint16
	acks    int
	payload [BlockSize]byte
}

func (w *wrapConn) Read(b []byte) (int, error) {
	if w.sent > w.full {
		return 0, timeoutErr{}
	}
	w.sent++
	binary.BigEndian.PutUint16(b[0:2], opDATA)
	binary.BigEndian.PutUint16(b[2:4], uint16(w.sent))
	if w.sent > w.full {
		return headerSize + copy(b[headerSize:], "end"), nil
	}
	return headerSize + copy(b[headerSize:], w.payload[:]), nil
}

func (w *wrapConn) Write(b []byte) (int, error) {
	if binary.BigEndian.Uint16(b[0:2]) == opACK {
		w.lastACK = binary.BigEndian.Uint16(b[2:4])
		w.acks++
	}
	return len(b), nil
}

func (w *wrapConn) SetReadDeadline(time.Time) error { return nil }

type countWriter struct{ n int64 }

func (c *countWriter) Write(b []byte) (int, error) {
	c.n += int64(len(b))
	return len(b), nil
}

func TestGetBlockWrap(t *testing.T) {
	const full = 65536 + 10
	conn := &wrapConn{full: full}
	var out countWriter
	n, err := New(nil).GetConn(conn, "big.bin", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	want := int64(full)*BlockSize + 3
	if n != want || out.n != want {
		t.Fatalf("got n=%d out=%d, want %d", n, out.n, want)
	}
	if conn.acks != full+1 || conn.lastACK != (full+1)%65536 {
		t.Fatalf("got %d ACKs, last %d", conn.acks, conn.lastACK)
	}
}

func TestGetServerErrorMalformed(t *testing.T) {
	for _, tc := range []struct {
		pkt  []byte
		code ErrorCode
		msg  string
	}{
		{[]byte{0, 5, 0, 1, 'n', 'o'}, ErrCodeNotFound, "no"},
		{[]byte{0, 5, 0, 2}, ErrCodeAccessViolation, ""},
		{[]byte{0, 5, 0, 0, 'a', 0, 'b'}, ErrCodeUndefined, "a"},
	} {
		conn := &mockConn{reads: []mockPacket{{data: tc.pkt}}}
		var out bytes.Buffer
		_, err := New(nil).GetConn(conn, "f", &out)
		var srvErr *ServerError
		if !errors.As(err, &srvErr) || srvErr.Code != tc.code || srvErr.Message != tc.msg {
			t.Fatalf("pkt %x: got %v", tc.pkt, err)
		}
	}
}

type badWriter struct {
	n   int
	err error
}

func (w *badWriter) Write(b []byte) (int, error) {
	if w.n > len(b) {
		return len(b), w.err
	}
	return w.n, w.err
}

func TestGetWriteErrorSendsError(t *testing.T) {
	errDisk := errors.New("disk")
	for _, tc := range []struct {
		w    *badWriter
		want error
		n    int64
	}{
		{&badWriter{n: 0, err: errDisk}, errDisk, 0},
		{&badWriter{n: 2}, io.ErrShortWrite, 2},
	} {
		conn := &mockConn{reads: []mockPacket{{data: makeData(1, []byte("hello"))}}}
		n, err := New(nil).GetConn(conn, "f", tc.w)
		if !errors.Is(err, tc.want) || n != tc.n {
			t.Fatalf("got n=%d err=%v, want n=%d err=%v", n, err, tc.n, tc.want)
		}
		wantPkt := []byte{0, 5, 0, 0, 'w', 'r', 'i', 't', 'e', ' ', 'f', 'a', 'i', 'l', 'e', 'd', 0}
		if len(conn.writes) != 2 || !bytes.Equal(conn.writes[1], wantPkt) {
			t.Fatalf("expected RRQ then ERROR, got %x", conn.writes)
		}
	}
}

func TestGetRRQRetransmit(t *testing.T) {
	conn := &mockConn{
		reads: []mockPacket{
			{err: timeoutErr{}},
			{err: netdev.ErrTimeout},
			{data: makeData(1, []byte("x"))},
		},
	}
	var out bytes.Buffer
	if _, err := New(nil).GetConn(conn, "f", &out); err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if len(conn.writes) != 4 {
		t.Fatalf("got %d writes, want 4", len(conn.writes))
	}
	for i := 1; i < 3; i++ {
		if !bytes.Equal(conn.writes[i], conn.writes[0]) {
			t.Fatalf("write %d is not the RRQ: %x", i, conn.writes[i])
		}
	}
	if !bytes.Equal(conn.writes[3], makeACK(1)) {
		t.Fatalf("expected ACK 1, got %x", conn.writes[3])
	}
}

func TestGetReadError(t *testing.T) {
	boom := errors.New("boom")
	conn := &mockConn{reads: []mockPacket{{err: boom}}}
	var out bytes.Buffer
	if _, err := New(nil).GetConn(conn, "f", &out); err != boom {
		t.Fatalf("expected boom, got %v", err)
	}
	if len(conn.writes) != 1 {
		t.Fatalf("expected only the RRQ, got %d writes", len(conn.writes))
	}
}

func TestGetEmptyFile(t *testing.T) {
	conn := &mockConn{reads: []mockPacket{{data: makeData(1, nil)}}}
	var out bytes.Buffer
	n, err := New(nil).GetConn(conn, "f", &out)
	if err != nil || n != 0 || len(conn.writes) != 2 || !bytes.Equal(conn.writes[1], makeACK(1)) {
		t.Fatalf("got n=%d err=%v writes=%x", n, err, conn.writes)
	}
}

func TestNetdevConnNegative(t *testing.T) {
	md := &mockNetdev{recvN: -1, recvErr: netdev.ErrTimeout}
	nc := netdevConn{dev: md, fd: 1}
	n, err := nc.Read(make([]byte, 8))
	if n != 0 || !isTimeout(err) {
		t.Fatalf("got n=%d err=%v", n, err)
	}
}

func TestResolveAddrPort(t *testing.T) {
	errDNS := errors.New("dns")
	for _, tc := range []struct {
		addr    string
		hostIP  string
		hostErr error
		want    string
		err     error
	}{
		{addr: "10.0.0.1:69", want: "10.0.0.1:69"},
		{addr: "[::ffff:10.0.0.1]:69", want: "10.0.0.1:69"},
		{addr: "tftp.local:6969", hostIP: "192.168.1.5", want: "192.168.1.5:6969"},
		{addr: "tftp.local:6969", hostErr: errDNS, err: errDNS},
		{addr: "tftp.local:69", hostIP: "2001:db8::1", err: ErrInvalidAddr},
		{addr: "10.0.0.1:0", err: ErrInvalidAddr},
		{addr: "tftp.local:0", err: ErrInvalidAddr},
		{addr: "0.0.0.0:69", err: ErrInvalidAddr},
		{addr: "[2001:db8::1]:69", err: ErrInvalidAddr},
		{addr: "tftp.local:65536", err: ErrInvalidAddr},
		{addr: "tftp.local:6x", err: ErrInvalidAddr},
		{addr: "tftp.local:", err: ErrInvalidAddr},
		{addr: "tftp.local", err: ErrInvalidAddr},
		{addr: ":69", err: ErrInvalidAddr},
	} {
		md := &mockNetdev{hostErr: tc.hostErr}
		if tc.hostIP != "" {
			md.hostIP = netip.MustParseAddr(tc.hostIP)
		}
		ap, err := resolveAddrPort(md, tc.addr)
		if tc.err != nil {
			if !errors.Is(err, tc.err) {
				t.Errorf("%s: got %v %v, want %v", tc.addr, ap, err, tc.err)
			}
			continue
		}
		if err != nil || ap != netip.MustParseAddrPort(tc.want) {
			t.Errorf("%s: got %v %v, want %s", tc.addr, ap, err, tc.want)
		}
	}
}

func TestNextLocalPort(t *testing.T) {
	var c Client
	p := c.nextLocalPort()
	if p < ephemeralPortMin {
		t.Fatalf("port %d below range", p)
	}
	c.eport = ephemeralPortMax - 1
	if p := c.nextLocalPort(); p != ephemeralPortMax {
		t.Fatalf("got %d, want %d", p, ephemeralPortMax)
	}
	if p := c.nextLocalPort(); p != ephemeralPortMin {
		t.Fatalf("got %d, want wrap to %d", p, ephemeralPortMin)
	}
}

func TestGetNetascii(t *testing.T) {
	head := append(bytes.Repeat([]byte("a"), BlockSize-1), '\r')
	for _, tc := range []struct {
		name   string
		blocks [][]byte
		want   string
	}{
		{"single", [][]byte{[]byte("x\r\ny\r\x00z\rq\r")}, "x\ny\rz\rq\r"},
		{"split CR LF", [][]byte{head, []byte("\nb")}, string(head[:BlockSize-1]) + "\nb"},
		{"split CR NUL", [][]byte{head, []byte("\x00b")}, string(head) + "b"},
		{"split CR other", [][]byte{head, []byte("b")}, string(head) + "b"},
		{"split CR empty", [][]byte{head, nil}, string(head)},
	} {
		var reads []mockPacket
		for i, b := range tc.blocks {
			reads = append(reads, mockPacket{data: makeData(uint16(i+1), b)})
		}
		conn := &mockConn{reads: reads}
		var c Client
		if err := c.Configure(Config{Mode: ModeNetascii}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		n, err := c.GetConn(conn, "f", &out)
		if err != nil || out.String() != tc.want || n != int64(len(tc.want)) {
			t.Fatalf("%s: got n=%d err=%v %q, want %q", tc.name, n, err, out.String(), tc.want)
		}
		wantRRQ := []byte("\x00\x01f\x00netascii\x00")
		if !bytes.Equal(conn.writes[0], wantRRQ) {
			t.Fatalf("%s: RRQ %q, want %q", tc.name, conn.writes[0], wantRRQ)
		}
	}
}
