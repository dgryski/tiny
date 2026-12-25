package coap

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
	"time"

	"tinygo.org/x/drivers/netdev"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

type mockConn struct {
	handler   func(req []byte) ([][]byte, error)
	writes    [][]byte
	pending   [][]byte
	deadlines []time.Time
	waits     []time.Duration
}

func (m *mockConn) Write(b []byte) (int, error) {
	cp := make([]byte, len(b))
	copy(cp, b)
	m.writes = append(m.writes, cp)
	if m.handler != nil {
		pkts, err := m.handler(cp)
		if err != nil {
			return len(b), nil
		}
		m.pending = append(m.pending, pkts...)
	}
	return len(b), nil
}

func (m *mockConn) Read(b []byte) (int, error) {
	if len(m.pending) == 0 {
		return 0, timeoutErr{}
	}
	pkt := m.pending[0]
	m.pending = m.pending[1:]
	return copy(b, pkt), nil
}

func (m *mockConn) SetReadDeadline(t time.Time) error {
	m.deadlines = append(m.deadlines, t)
	m.waits = append(m.waits, time.Until(t))
	return nil
}

func buildResp(t Type, code Code, mid uint16, tok []byte, hasBlock2 bool, blockNum uint32, more bool, szx uint8, payload []byte) []byte {
	var buf [1024]byte
	buf[0] = (coapVersion << 6) | (uint8(t) << 4) | uint8(len(tok))
	buf[1] = uint8(code)
	binary.BigEndian.PutUint16(buf[2:4], mid)
	pos := 4 + copy(buf[4:], tok)
	if hasBlock2 {
		val := (blockNum << 4) | uint32(szx&0x07)
		if more {
			val |= 0x08
		}
		pos, _ = appendOptionUint(buf[:], pos, optBlock2, val)
	}
	if len(payload) > 0 {
		buf[pos] = payloadMarker
		pos++
		pos += copy(buf[pos:], payload)
	}
	out := make([]byte, pos)
	copy(out, buf[:pos])
	return out
}

func TestGetPiggybacked(t *testing.T) {
	want := []byte("hello coap")
	conn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			mid := binary.BigEndian.Uint16(req[2:4])
			tkl := int(req[0] & 0x0f)
			tok := req[4 : 4+tkl]
			return [][]byte{buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, want)}, nil
		},
	}

	var c Client
	var out bytes.Buffer
	code, n, err := c.GetConn(conn, "/a/b?k=1&v=2", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if code != Content || n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("got code=%v n=%d body=%q", code, n, out.Bytes())
	}
}

func TestGetBlock2MultiBlock(t *testing.T) {
	full := bytes.Repeat([]byte("0123456789abcdef"), 60) // 960 bytes
	conn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			resp, err := decodeResponse(req)
			if err != nil {
				t.Fatalf("decode req: %v", err)
			}
			sz := 1 << (resp.block2SZX + 4)
			start := int(resp.block2Num) * sz
			end := start + sz
			more := true
			if end >= len(full) {
				end = len(full)
				more = false
			}
			return [][]byte{buildResp(
				Acknowledgement, Content, resp.mid, resp.token,
				true, resp.block2Num, more, resp.block2SZX, full[start:end],
			)}, nil
		},
	}

	c := New(nil)
	if err := c.Configure(Config{BlockSize: BlockSize256}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, n, err := c.GetConn(conn, "/config.txt", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if code != Content || n != int64(len(full)) || !bytes.Equal(out.Bytes(), full) {
		t.Fatalf("got code=%v n=%d want %d", code, n, len(full))
	}
	if len(conn.writes) != 4 {
		t.Fatalf("expected 4 block requests, got %d", len(conn.writes))
	}
}

func TestGetSeparateResponse(t *testing.T) {
	want := []byte("separate payload")
	conn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			if Type((req[0]>>4)&0x03) == Acknowledgement {
				return nil, nil
			}
			mid := binary.BigEndian.Uint16(req[2:4])
			tkl := int(req[0] & 0x0f)
			tok := req[4 : 4+tkl]
			emptyACK := buildResp(Acknowledgement, Empty, mid, nil, false, 0, false, 0, nil)
			sepCON := buildResp(Confirmable, Content, 0x4242, tok, false, 0, false, 0, want)
			return [][]byte{emptyACK, sepCON}, nil
		},
	}

	var c Client
	var out bytes.Buffer
	code, n, err := c.GetConn(conn, "/slow", &out)
	if err != nil {
		t.Fatalf("GetConn failed: %v", err)
	}
	if code != Content || n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("got code=%v n=%d body=%q", code, n, out.Bytes())
	}
	if len(conn.writes) != 2 {
		t.Fatalf("expected request + ACK for separate CON, got %d writes", len(conn.writes))
	}
	ack := conn.writes[1]
	if Type((ack[0]>>4)&0x03) != Acknowledgement || binary.BigEndian.Uint16(ack[2:4]) != 0x4242 {
		t.Fatalf("unexpected ACK: %x", ack)
	}
}

func TestRetryOnTimeout(t *testing.T) {
	calls := 0
	want := []byte("ok after retry")
	conn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			calls++
			if calls == 1 {
				return nil, nil // Drop first request.
			}
			mid := binary.BigEndian.Uint16(req[2:4])
			tkl := int(req[0] & 0x0f)
			tok := req[4 : 4+tkl]
			return [][]byte{buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, want)}, nil
		},
	}

	var c Client
	if err := c.Configure(Config{Timeout: 5 * time.Millisecond, Retries: 2}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, _, err := c.GetConn(conn, "/retry", &out)
	if err != nil || code != Content || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("got err=%v code=%v body=%q", err, code, out.Bytes())
	}
	if len(conn.writes) != 2 || !bytes.Equal(conn.writes[0], conn.writes[1]) {
		t.Fatalf("expected identical retransmit")
	}
}

func TestStatusErrorAndReset(t *testing.T) {
	conn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			mid := binary.BigEndian.Uint16(req[2:4])
			tkl := int(req[0] & 0x0f)
			tok := req[4 : 4+tkl]
			return [][]byte{buildResp(Acknowledgement, NotFound, mid, tok, false, 0, false, 0, []byte("nope"))}, nil
		},
	}

	var c Client
	var out bytes.Buffer
	code, _, err := c.GetConn(conn, "/missing", &out)
	if code != NotFound || !errors.Is(err, StatusError{Code: NotFound}) {
		t.Fatalf("got code=%v err=%v", code, err)
	}

	rstConn := &mockConn{
		handler: func(req []byte) ([][]byte, error) {
			mid := binary.BigEndian.Uint16(req[2:4])
			return [][]byte{buildResp(Reset, Empty, mid, nil, false, 0, false, 0, nil)}, nil
		},
	}
	if _, _, err := c.GetConn(rstConn, "/rst", nil); !errors.Is(err, ErrReset) {
		t.Fatalf("expected ErrReset, got %v", err)
	}
}

func TestConfigureValidation(t *testing.T) {
	var c Client
	for _, cfg := range []Config{
		{Timeout: -time.Second},
		{Retries: -1},
		{Retries: MaxRetries + 1},
		{BlockSize: BlockSize(99)},
	} {
		if err := c.Configure(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("cfg %+v: expected ErrInvalidConfig, got %v", cfg, err)
		}
	}
}

type mockNetdev struct {
	host   netip.Addr
	conn   *mockConn
	bound  netip.AddrPort
	remote netip.AddrPort
	closed bool
}

func (m *mockNetdev) GetHostByName(name string) (netip.Addr, error) {
	if m.host.IsValid() {
		return m.host, nil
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
	return m.conn.Read(buf)
}
func (m *mockNetdev) Close(sockfd int) error                      { m.closed = true; return nil }
func (m *mockNetdev) SetSockOpt(int, int, int, interface{}) error { return netdev.ErrNotSupported }

func TestGetViaNetdev(t *testing.T) {
	want := []byte("coap netdev ok")
	md := &mockNetdev{
		conn: &mockConn{
			handler: func(req []byte) ([][]byte, error) {
				mid := binary.BigEndian.Uint16(req[2:4])
				tkl := int(req[0] & 0x0f)
				tok := req[4 : 4+tkl]
				return [][]byte{buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, want)}, nil
			},
		},
	}
	c := New(md)
	var out bytes.Buffer
	code, n, err := c.Get("10.0.0.4:5683", "/config.txt", &out)
	if err != nil || code != Content || n != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("Get failed: code=%v n=%d err=%v body=%q", code, n, err, out.Bytes())
	}
	if !md.closed || md.remote != netip.MustParseAddrPort("10.0.0.4:5683") || md.bound.Port() < ephemeralPortMin {
		t.Fatalf("unexpected netdev state: closed=%v remote=%v bound=%v", md.closed, md.remote, md.bound)
	}
}

func reqIDs(req []byte) (uint16, []byte) {
	tkl := int(req[0] & 0x0f)
	return binary.BigEndian.Uint16(req[2:4]), req[4 : 4+tkl]
}

type testOpt struct {
	num uint16
	val []byte
}

// parseOpts returns the options and payload of a well formed message.
func parseOpts(t *testing.T, pkt []byte) ([]testOpt, []byte) {
	t.Helper()
	pos := headerSize + int(pkt[0]&0x0f)
	var opts []testOpt
	var num uint32
	for pos < len(pkt) {
		if pkt[pos] == payloadMarker {
			return opts, pkt[pos+1:]
		}
		d, l := pkt[pos]>>4, pkt[pos]&0x0f
		pos++
		delta, next, err := decodeExtNibble(pkt, pos, d)
		if err != nil {
			t.Fatalf("bad delta in %x", pkt)
		}
		length, next, err := decodeExtNibble(pkt, next, l)
		if err != nil {
			t.Fatalf("bad length in %x", pkt)
		}
		pos = next
		num += delta
		opts = append(opts, testOpt{uint16(num), pkt[pos : pos+int(length)]})
		pos += int(length)
	}
	return opts, nil
}

type blockResp struct {
	typ     Type
	code    Code
	mid     uint16
	tok     []byte
	etag    []byte
	block2  bool
	num     uint32
	more    bool
	szx     uint8
	payload []byte
}

func (r blockResp) bytes() []byte {
	if r.code == 0 && r.typ != Reset {
		r.code = Content
	}
	buf := make([]byte, 2048)
	buf[0] = (coapVersion << 6) | (uint8(r.typ) << 4) | uint8(len(r.tok))
	buf[1] = uint8(r.code)
	binary.BigEndian.PutUint16(buf[2:4], r.mid)
	pos := 4 + copy(buf[4:], r.tok)
	prev := uint16(0)
	if r.etag != nil {
		pos, _ = appendOptionHeader(buf, pos, optETag, uint16(len(r.etag)))
		pos += copy(buf[pos:], r.etag)
		prev = optETag
	}
	if r.block2 {
		val := (r.num << 4) | uint32(r.szx)
		if r.more {
			val |= 0x08
		}
		pos, _ = appendOptionUint(buf, pos, optBlock2-prev, val)
	}
	if len(r.payload) > 0 {
		buf[pos] = payloadMarker
		pos++
		pos += copy(buf[pos:], r.payload)
	}
	return buf[:pos]
}

// blockConn serves full in blocks. serve picks the response block for a request.
func blockConn(t *testing.T, full []byte, serve func(i int, req decodedResp) blockResp) *mockConn {
	i := 0
	return &mockConn{handler: func(b []byte) ([][]byte, error) {
		req, err := decodeResponse(b)
		if err != nil {
			t.Fatalf("decode req: %v", err)
		}
		r := serve(i, req)
		i++
		r.typ = Acknowledgement
		r.mid = req.mid
		r.tok = req.token
		r.block2 = true
		if r.payload == nil {
			size := 1 << (r.szx + 4)
			start := int(r.num) * size
			end := start + size
			if end >= len(full) {
				end = len(full)
			} else {
				r.more = true
			}
			r.payload = full[start:end]
		}
		return [][]byte{r.bytes()}, nil
	}}
}

func TestOptionHeaderBoundaries(t *testing.T) {
	for _, tc := range []struct {
		v    uint16
		size int
	}{{0, 1}, {12, 1}, {13, 2}, {268, 2}, {269, 3}, {65535, 3}} {
		var buf [8]byte
		pos, err := appendOptionHeader(buf[:], 0, tc.v, tc.v)
		if err != nil || pos != 1+2*(tc.size-1) {
			t.Fatalf("v=%d pos=%d err=%v", tc.v, pos, err)
		}
		d, next, err := decodeExtNibble(buf[:], 1, buf[0]>>4)
		if err != nil || d != uint32(tc.v) {
			t.Fatalf("v=%d delta=%d err=%v", tc.v, d, err)
		}
		l, next, err := decodeExtNibble(buf[:], next, buf[0]&0x0f)
		if err != nil || l != uint32(tc.v) || next != pos {
			t.Fatalf("v=%d len=%d next=%d err=%v", tc.v, l, next, err)
		}
	}
}

func encodeGet(path string) ([]byte, error) {
	var buf [txBufSize]byte
	n, err := encodeRequest(buf[:], Confirmable, GET, 1, nil, path, false, 0, false, 0, 0, nil)
	return buf[:n], err
}

func TestUriPathLengths(t *testing.T) {
	for _, n := range []int{12, 13, 255} {
		pkt, err := encodeGet("/" + string(bytes.Repeat([]byte{'a'}, n)))
		if err != nil {
			t.Fatalf("len %d: %v", n, err)
		}
		opts, _ := parseOpts(t, pkt)
		if len(opts) != 1 || opts[0].num != optUriPath || len(opts[0].val) != n {
			t.Fatalf("len %d: opts %v", n, opts)
		}
	}
	for _, n := range []int{256, 269, 300} {
		if _, err := encodeGet("/" + string(bytes.Repeat([]byte{'a'}, n))); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("len %d: expected ErrInvalidPath, got %v", n, err)
		}
	}
}

func TestUriSegments(t *testing.T) {
	for _, tc := range []struct {
		path string
		want []testOpt
	}{
		{"", nil},
		{"/", nil},
		{"/a//b/", []testOpt{{11, []byte("a")}, {11, nil}, {11, []byte("b")}, {11, nil}}},
		{"/a%2Fb%20c", []testOpt{{11, []byte("a/b c")}}},
		{"/x?k=1&&v", []testOpt{{11, []byte("x")}, {15, []byte("k=1")}, {15, nil}, {15, []byte("v")}}},
		{"/x?", []testOpt{{11, []byte("x")}}},
	} {
		pkt, err := encodeGet(tc.path)
		if err != nil {
			t.Fatalf("%q: %v", tc.path, err)
		}
		opts, _ := parseOpts(t, pkt)
		if len(opts) != len(tc.want) {
			t.Fatalf("%q: got %d opts want %d", tc.path, len(opts), len(tc.want))
		}
		for i := range opts {
			if opts[i].num != tc.want[i].num || !bytes.Equal(opts[i].val, tc.want[i].val) {
				t.Fatalf("%q: opt %d = %d %q", tc.path, i, opts[i].num, opts[i].val)
			}
		}
	}
	for _, p := range []string{"/a%2", "/a%zz", "/a?b=%g0"} {
		if _, err := encodeGet(p); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("%q: expected ErrInvalidPath, got %v", p, err)
		}
	}
}

func TestPostOptionOrder(t *testing.T) {
	var buf [txBufSize]byte
	n, err := encodeRequest(buf[:], Confirmable, POST, 7, []byte{1, 2}, "/a/b?q=1", true, AppJSON, true, 3, 2, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	opts, payload := parseOpts(t, buf[:n])
	want := []uint16{optUriPath, optUriPath, optContentFormat, optUriQuery, optBlock2}
	if len(opts) != len(want) {
		t.Fatalf("got %v", opts)
	}
	for i := range opts {
		if opts[i].num != want[i] {
			t.Fatalf("opt %d = %d want %d", i, opts[i].num, want[i])
		}
	}
	if decodeUint(opts[2].val) != uint32(AppJSON) || decodeUint(opts[4].val) != 3<<4|2 {
		t.Fatalf("bad option values %v", opts)
	}
	if string(payload) != "{}" {
		t.Fatalf("payload %q", payload)
	}
}

var deltaWrapPkt = []byte{0x40, 0x45, 0x00, 0x01, 0xe0, 0xfe, 0xf2, 0xd1, 0x0b, 0x08, 0xff, 0x78}

func TestDecodeMalformed(t *testing.T) {
	for _, tc := range []struct {
		name string
		pkt  []byte
	}{
		{"short", []byte{0x40, 0x45, 0}},
		{"version", []byte{0x80, 0x45, 0, 1}},
		{"marker no payload", []byte{0x40, 0x45, 0, 1, 0xff}},
		{"tkl 9", append([]byte{0x49, 0x45, 0, 1}, make([]byte, 9)...)},
		{"tkl 15", append([]byte{0x4f, 0x45, 0, 1}, make([]byte, 15)...)},
		{"token truncated", []byte{0x44, 0x45, 0, 1, 1, 2}},
		{"delta nibble 15", []byte{0x40, 0x45, 0, 1, 0xf1, 0}},
		{"length nibble 15", []byte{0x40, 0x45, 0, 1, 0x1f, 0}},
		{"ext delta truncated", []byte{0x40, 0x45, 0, 1, 0xe0, 0x01}},
		{"ext length truncated", []byte{0x40, 0x45, 0, 1, 0x1d}},
		{"value truncated", []byte{0x40, 0x45, 0, 1, 0x13, 1, 2}},
		{"delta overflow", deltaWrapPkt},
		{"block2 4 bytes", []byte{0x40, 0x45, 0, 1, 0xd4, 0x0a, 0, 0, 0, 0x08}},
		{"block2 szx 7", []byte{0x40, 0x45, 0, 1, 0xd1, 0x0a, 0x07}},
		{"etag empty", []byte{0x40, 0x45, 0, 1, 0x40}},
		{"etag 9 bytes", append([]byte{0x40, 0x45, 0, 1, 0x49}, make([]byte, 9)...)},
		{"empty with token", []byte{0x61, 0x00, 0, 1, 0xaa}},
		{"empty with payload", []byte{0x60, 0x00, 0, 1, 0xff, 1}},
		{"class 1", []byte{0x40, 0x20, 0, 1}},
		{"class 6", []byte{0x40, 0xc0, 0, 1}},
		{"class 7", []byte{0x40, 0xe1, 0, 1}},
	} {
		if _, err := decodeResponse(tc.pkt); !errors.Is(err, ErrInvalidPacket) {
			t.Errorf("%s: expected ErrInvalidPacket, got %v", tc.name, err)
		}
	}
}

func TestDecodeValid(t *testing.T) {
	r, err := decodeResponse([]byte{0x60, 0x00, 0x12, 0x34})
	if err != nil || r.msgType != Acknowledgement || r.code != Empty || r.mid != 0x1234 {
		t.Fatalf("empty ack: %+v %v", r, err)
	}
	pkt := blockResp{typ: Acknowledgement, mid: 9, tok: []byte{1}, etag: []byte{0xde, 0xad}, block2: true, num: maxBlockNum, more: true, szx: 6, payload: []byte("x")}.bytes()
	r, err = decodeResponse(pkt)
	if err != nil || !r.hasBlock2 || r.block2Num != maxBlockNum || !r.block2More || r.block2SZX != 6 {
		t.Fatalf("block2: %+v %v", r, err)
	}
	if !r.hasETag || !bytes.Equal(r.etag[:r.etagLen], []byte{0xde, 0xad}) || string(r.payload) != "x" {
		t.Fatalf("etag/payload: %+v", r)
	}
}

func FuzzDecodeResponse(f *testing.F) {
	f.Add(deltaWrapPkt)
	f.Add([]byte{0x40, 0x45, 0, 1, 0xff, 1})
	f.Add([]byte{0x60, 0x00, 0, 1})
	f.Add([]byte{0x40, 0x45, 0, 1, 0xd4, 0x0a, 0, 0, 0, 0x08})
	f.Add(blockResp{typ: Confirmable, mid: 9, tok: []byte{1, 2, 3, 4}, etag: []byte{1}, block2: true, num: 5, more: true, szx: 2, payload: []byte("hi")}.bytes())
	f.Fuzz(func(t *testing.T, pkt []byte) {
		r, err := decodeResponse(pkt)
		if err != nil {
			return
		}
		if len(r.token) > maxTokenLen || r.block2SZX > 6 || r.etagLen > maxETagLen || r.block2Num > maxBlockNum {
			t.Fatalf("out of range: %+v", r)
		}
		if r.code == Empty && (len(r.token) != 0 || len(pkt) != headerSize) {
			t.Fatalf("empty message with data: %x", pkt)
		}
		if cl := r.code.Class(); cl == 1 || cl >= 6 {
			t.Fatalf("reserved class accepted: %x", pkt)
		}
	})
}

func TestBlock2MIDTokenPerBlock(t *testing.T) {
	full := bytes.Repeat([]byte("x"), 100)
	conn := blockConn(t, full, func(i int, req decodedResp) blockResp {
		return blockResp{num: req.block2Num, szx: req.block2SZX}
	})
	c := New(nil)
	if err := c.Configure(Config{BlockSize: BlockSize32}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/f", &out); err != nil || !bytes.Equal(out.Bytes(), full) {
		t.Fatalf("err=%v len=%d", err, out.Len())
	}
	if len(conn.writes) != 4 {
		t.Fatalf("writes %d", len(conn.writes))
	}
	seen := map[string]bool{}
	for i, w := range conn.writes {
		mid, tok := reqIDs(w)
		mid0, _ := reqIDs(conn.writes[0])
		if mid != mid0+uint16(i) {
			t.Fatalf("mid %d = %d", i, mid)
		}
		if seen[string(tok)] {
			t.Fatalf("token reused: %x", tok)
		}
		seen[string(tok)] = true
	}
}

func TestBlock2ServerSmallerSZX(t *testing.T) {
	full := bytes.Repeat([]byte("0123456789"), 20)
	var reqSZX []uint8
	conn := blockConn(t, full, func(i int, req decodedResp) blockResp {
		reqSZX = append(reqSZX, req.block2SZX)
		return blockResp{num: req.block2Num, szx: 2}
	})
	c := New(nil)
	if err := c.Configure(Config{BlockSize: BlockSize256}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/f", &out); err != nil || !bytes.Equal(out.Bytes(), full) {
		t.Fatalf("err=%v len=%d", err, out.Len())
	}
	if len(reqSZX) != 4 || reqSZX[0] != 4 || reqSZX[1] != 2 || reqSZX[3] != 2 {
		t.Fatalf("request szx %v", reqSZX)
	}
}

func TestBlock2DowngradeMidTransfer(t *testing.T) {
	full := bytes.Repeat([]byte("abcdefgh"), 25)
	conn := blockConn(t, full, func(i int, req decodedResp) blockResp {
		if i == 0 {
			return blockResp{num: 0, szx: 2}
		}
		off := req.block2Num << (req.block2SZX + 4)
		return blockResp{num: off >> 5, szx: 1}
	})
	c := New(nil)
	if err := c.Configure(Config{BlockSize: BlockSize64}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/f", &out); err != nil || !bytes.Equal(out.Bytes(), full) {
		t.Fatalf("err=%v got %q", err, out.Bytes())
	}
}

func TestBlock2Mismatch(t *testing.T) {
	full := bytes.Repeat([]byte("z"), 300)
	for _, tc := range []struct {
		name  string
		serve func(i int, req decodedResp) blockResp
	}{
		{"repeat block 0", func(i int, req decodedResp) blockResp { return blockResp{szx: req.block2SZX} }},
		{"skip block", func(i int, req decodedResp) blockResp { return blockResp{num: req.block2Num * 2, szx: req.block2SZX} }},
		{"larger szx", func(i int, req decodedResp) blockResp { return blockResp{num: req.block2Num, szx: req.block2SZX + 1} }},
		{"short block with more", func(i int, req decodedResp) blockResp {
			return blockResp{num: req.block2Num, szx: req.block2SZX, more: true, payload: []byte("short")}
		}},
	} {
		c := New(nil)
		if err := c.Configure(Config{BlockSize: BlockSize64}); err != nil {
			t.Fatal(err)
		}
		conn := blockConn(t, full, tc.serve)
		if _, _, err := c.GetConn(conn, "/f", nil); !errors.Is(err, ErrBlockMismatch) {
			t.Errorf("%s: expected ErrBlockMismatch, got %v", tc.name, err)
		}
		if len(conn.writes) > 2 {
			t.Errorf("%s: %d requests", tc.name, len(conn.writes))
		}
	}

	// A later block without Block2 is rejected too.
	n := 0
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		mid, tok := reqIDs(b)
		n++
		r := blockResp{typ: Acknowledgement, mid: mid, tok: tok, block2: n == 1, more: true, szx: 2, payload: full[:64]}
		return [][]byte{r.bytes()}, nil
	}}
	c := New(nil)
	if _, _, err := c.GetConn(conn, "/f", nil); !errors.Is(err, ErrBlockMismatch) {
		t.Fatalf("missing block2: %v", err)
	}
}

func TestBlock2ETag(t *testing.T) {
	full := bytes.Repeat([]byte("e"), 100)
	for _, tc := range []struct {
		name string
		etag func(i int) []byte
		want error
	}{
		{"same", func(int) []byte { return []byte{1, 2, 3} }, nil},
		{"changed", func(i int) []byte { return []byte{1, 2, byte(i)} }, ErrETagMismatch},
		{"dropped", func(i int) []byte {
			if i == 0 {
				return []byte{1}
			}
			return nil
		}, ErrETagMismatch},
		{"added", func(i int) []byte {
			if i == 0 {
				return nil
			}
			return []byte{1}
		}, ErrETagMismatch},
	} {
		conn := blockConn(t, full, func(i int, req decodedResp) blockResp {
			return blockResp{num: req.block2Num, szx: req.block2SZX, etag: tc.etag(i)}
		})
		c := New(nil)
		if err := c.Configure(Config{BlockSize: BlockSize32}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		_, n, err := c.GetConn(conn, "/f", &out)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err=%v want %v", tc.name, err, tc.want)
		}
		if tc.want != nil && n != 32 {
			t.Errorf("%s: wrote %d bytes", tc.name, n)
		}
	}
}

func TestPostBlock2FollowUp(t *testing.T) {
	full := bytes.Repeat([]byte("p"), 40)
	var reqs [][]byte
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		reqs = append(reqs, b)
		req, _ := decodeResponse(b)
		num := uint32(0)
		if req.hasBlock2 {
			num = req.block2Num
		}
		start := int(num) * 16
		end := start + 16
		more := end < len(full)
		if !more {
			end = len(full)
		}
		r := blockResp{typ: Acknowledgement, code: Changed, mid: req.mid, tok: req.token, block2: true, num: num, more: more, szx: 0, payload: full[start:end]}
		return [][]byte{r.bytes()}, nil
	}}
	var c Client
	var out bytes.Buffer
	code, _, err := c.DoConn(conn, POST, "/r", true, AppJSON, []byte("{}"), &out)
	if err != nil || code != Changed || !bytes.Equal(out.Bytes(), full) {
		t.Fatalf("code=%v err=%v body=%q", code, err, out.Bytes())
	}
	if len(reqs) != 3 {
		t.Fatalf("requests %d", len(reqs))
	}
	for i, r := range reqs {
		opts, payload := parseOpts(t, r)
		if Code(r[1]) != POST {
			t.Fatalf("req %d method %v", i, Code(r[1]))
		}
		hasCF, hasB2 := false, false
		for _, o := range opts {
			hasCF = hasCF || o.num == optContentFormat
			hasB2 = hasB2 || o.num == optBlock2
		}
		if i == 0 && (!hasCF || hasB2 || string(payload) != "{}") {
			t.Fatalf("first request %x", r)
		}
		if i > 0 && (hasCF || !hasB2 || payload != nil) {
			t.Fatalf("follow-up request %x", r)
		}
	}
}

func TestNonConfirmableTimeout(t *testing.T) {
	conn := &mockConn{}
	c := New(nil)
	if err := c.Configure(Config{NonConfirmable: true, Timeout: time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GetConn(conn, "/n", nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if len(conn.writes) != 1 || Type((conn.writes[0][0]>>4)&3) != NonConfirmable {
		t.Fatalf("writes %x", conn.writes)
	}
}

func TestSeparateAckedThenTimeout(t *testing.T) {
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		mid, _ := reqIDs(b)
		return [][]byte{buildResp(Acknowledgement, Empty, mid, nil, false, 0, false, 0, nil)}, nil
	}}
	c := New(nil)
	if err := c.Configure(Config{Timeout: time.Millisecond, Retries: 2}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GetConn(conn, "/s", nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if len(conn.writes) != 1 {
		t.Fatalf("retransmitted after empty ACK: %d writes", len(conn.writes))
	}
}

func TestStrayLimit(t *testing.T) {
	for _, name := range []string{"token", "malformed"} {
		conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
			var pkts [][]byte
			for i := 0; i < 100; i++ {
				if name == "token" {
					pkts = append(pkts, buildResp(NonConfirmable, Content, uint16(i), []byte{9, 9}, false, 0, false, 0, nil))
				} else {
					pkts = append(pkts, []byte{0x50, 0xe0, 0, 1})
				}
			}
			return pkts, nil
		}}
		c := New(nil)
		if _, _, err := c.GetConn(conn, "/x", nil); !errors.Is(err, ErrStray) {
			t.Fatalf("%s: expected ErrStray, got %v", name, err)
		}
		if len(conn.writes) != 1 {
			t.Fatalf("%s: writes %d", name, len(conn.writes))
		}
	}
}

func TestBackoffDeadlines(t *testing.T) {
	conn := &mockConn{}
	c := New(nil)
	const timeout = time.Second
	if err := c.Configure(Config{Timeout: timeout, Retries: 3}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GetConn(conn, "/b", nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if len(conn.writes) != 4 || len(conn.waits) != 4 {
		t.Fatalf("writes=%d waits=%d", len(conn.writes), len(conn.waits))
	}
	const slack = 50 * time.Millisecond
	if w := conn.waits[0]; w < timeout-slack || w > timeout*3/2 {
		t.Fatalf("initial wait %v", w)
	}
	for i := 1; i < len(conn.waits); i++ {
		want := conn.waits[0] << i
		if d := conn.waits[i] - want; d < -slack || d > slack {
			t.Fatalf("wait %d = %v want %v", i, conn.waits[i], want)
		}
	}
}

func TestInitialWaitRandomized(t *testing.T) {
	c := New(nil)
	seen := map[time.Duration]bool{}
	for i := 0; i < 20; i++ {
		w := c.initialWait(DefaultTimeout)
		if w < DefaultTimeout || w > DefaultTimeout*3/2 {
			t.Fatalf("wait %v out of range", w)
		}
		seen[w] = true
	}
	if len(seen) < 2 {
		t.Fatalf("initial wait not randomized")
	}
}

func TestStrayKeepsDeadline(t *testing.T) {
	want := []byte("ok")
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		mid, tok := reqIDs(b)
		return [][]byte{
			buildResp(NonConfirmable, Content, 1, []byte{7}, false, 0, false, 0, nil),
			{0x40, 0x20, 0, 1},
			buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, want),
		}, nil
	}}
	var c Client
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/k", &out); err != nil || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("err=%v body=%q", err, out.Bytes())
	}
	if len(conn.deadlines) != 3 {
		t.Fatalf("deadlines %d", len(conn.deadlines))
	}
	for _, d := range conn.deadlines {
		if !d.Equal(conn.deadlines[0]) {
			t.Fatalf("deadline moved: %v", conn.deadlines)
		}
	}
}

func TestPiggybackMIDMismatch(t *testing.T) {
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		mid, tok := reqIDs(b)
		return [][]byte{
			buildResp(Acknowledgement, Content, mid+1, tok, false, 0, false, 0, []byte("wrong")),
			buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, []byte("right")),
		}, nil
	}}
	var c Client
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/m", &out); err != nil || out.String() != "right" {
		t.Fatalf("err=%v body=%q", err, out.Bytes())
	}
}

func TestReceiveTooBig(t *testing.T) {
	for _, size := range []int{rxBufSize - 1, rxBufSize, rxBufSize + 100} {
		conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
			mid, tok := reqIDs(b)
			r := blockResp{typ: Acknowledgement, mid: mid, tok: tok, payload: []byte{0}}
			r.payload = bytes.Repeat([]byte{'b'}, size-len(r.bytes())+1)
			return [][]byte{r.bytes()}, nil
		}}
		var c Client
		_, _, err := c.GetConn(conn, "/big", nil)
		if size < rxBufSize && err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if size >= rxBufSize && !errors.Is(err, ErrPacketTooBig) {
			t.Fatalf("size %d: expected ErrPacketTooBig, got %v", size, err)
		}
	}
}

func TestRSTForUnknownCON(t *testing.T) {
	want := []byte("real")
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		if Type((b[0]>>4)&3) != Confirmable {
			return nil, nil
		}
		mid, tok := reqIDs(b)
		return [][]byte{
			buildResp(Confirmable, Content, 0x7777, []byte{0xee}, false, 0, false, 0, []byte("other")),
			{0x40, 0x00, 0x66, 0x66},
			{0x40, 0x20, 0x55, 0x55},
			buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, want),
		}, nil
	}}
	var c Client
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/u", &out); err != nil || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("err=%v body=%q", err, out.Bytes())
	}
	if len(conn.writes) != 4 {
		t.Fatalf("writes %d", len(conn.writes))
	}
	for i, mid := range []uint16{0x7777, 0x6666, 0x5555} {
		w := conn.writes[i+1]
		if len(w) != 4 || Type((w[0]>>4)&3) != Reset || binary.BigEndian.Uint16(w[2:4]) != mid {
			t.Fatalf("write %d = %x, want RST %04x", i+1, w, mid)
		}
	}
}

func TestDuplicateSeparateCONReACKed(t *testing.T) {
	var firstTok []byte
	n := 0
	conn := &mockConn{handler: func(b []byte) ([][]byte, error) {
		if Type((b[0]>>4)&3) != Confirmable {
			return nil, nil
		}
		n++
		mid, tok := reqIDs(b)
		if n == 1 {
			firstTok = append([]byte(nil), tok...)
			return [][]byte{
				buildResp(Acknowledgement, Empty, mid, nil, false, 0, false, 0, nil),
				buildResp(Confirmable, Content, 0x4242, tok, false, 0, false, 0, []byte("one")),
			}, nil
		}
		return [][]byte{
			buildResp(Confirmable, Content, 0x4242, firstTok, false, 0, false, 0, []byte("one")),
			buildResp(Acknowledgement, Content, mid, tok, false, 0, false, 0, []byte("two")),
		}, nil
	}}
	var c Client
	var out bytes.Buffer
	if _, _, err := c.GetConn(conn, "/1", &out); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.GetConn(conn, "/2", &out); err != nil || out.String() != "onetwo" {
		t.Fatalf("err=%v body=%q", err, out.Bytes())
	}
	w := conn.writes[len(conn.writes)-1]
	if Type((w[0]>>4)&3) != Acknowledgement || binary.BigEndian.Uint16(w[2:4]) != 0x4242 {
		t.Fatalf("duplicate not re-ACKed: %x", w)
	}
}

func TestResolveAddrPort(t *testing.T) {
	md := &mockNetdev{}
	for _, tc := range []struct {
		addr string
		host string
		ok   bool
	}{
		{"10.0.0.1:5683", "", true},
		{"[::ffff:10.0.0.1]:5683", "", true},
		{"example.com:5683", "", true},
		{"10.0.0.1:0", "", false},
		{"[::1]:5683", "", false},
		{"example.com:0", "", false},
		{"example.com:5683", "2001:db8::1", false},
		{"example.com", "", false},
	} {
		md.host = netip.Addr{}
		if tc.host != "" {
			md.host = netip.MustParseAddr(tc.host)
		}
		ap, err := resolveAddrPort(md, tc.addr)
		if tc.ok != (err == nil) {
			t.Errorf("%s: ap=%v err=%v", tc.addr, ap, err)
		}
		if err == nil && !ap.Addr().Is4() {
			t.Errorf("%s: not IPv4: %v", tc.addr, ap)
		}
	}
}
