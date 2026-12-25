//go:build pico2_w

package main

import (
	"io"
	"log/slog"
	"machine"
	"net"
	"net/netip"
	"time"

	"github.com/dgryski/tiny/coap"
	"github.com/dgryski/tiny/tftp"
	"github.com/soypat/cyw43439"
	"github.com/soypat/cyw43439/examples/cywnet"
	"github.com/soypat/lneto"
	"github.com/soypat/lneto/udp"
	"tinygo.org/x/drivers/netlink"
)

type cywLink struct {
	stack      *cywnet.Stack
	tftpClient tftp.Client
	coapClient coap.Client
	rxBuf      []byte
	txBuf      []byte
	localPort  uint16
}

func initNetwork() (wifiLink, udpTransport) {
	l := &cywLink{localPort: 49152}
	l.tftpClient.Configure(tftpCfg)
	l.coapClient.Configure(coapCfg)
	return l, l
}

func (l *cywLink) NetConnect(params *netlink.ConnectParams) error {
	logger := slog.New(slog.NewTextHandler(machine.Serial, &slog.HandlerOptions{
		Level: slog.LevelError,
	}))
	devcfg := cyw43439.DefaultWifiConfig()
	devcfg.Logger = logger

	s, err := cywnet.NewConfiguredPicoWithStack(params.Ssid, params.Passphrase, devcfg, cywnet.StackConfig{
		Hostname:          "tftp-coap-node",
		MaxActiveUDPPorts: 2,
	})
	if err != nil {
		return err
	}
	l.stack = s

	go func() {
		for {
			send, recv, _ := s.RecvAndSend()
			if send == 0 && recv == 0 {
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()

	_, err = s.SetupWithDHCP(cywnet.DHCPConfig{})
	return err
}

func (l *cywLink) NetDisconnect() {}

func (l *cywLink) GetHardwareAddr() (net.HardwareAddr, error) {
	hw := l.stack.StackAsync().HardwareAddr()
	return net.HardwareAddr(hw[:]), nil
}

func (l *cywLink) dialUDP(server string) (*udp.Conn, error) {
	ap, err := netip.ParseAddrPort(server)
	if err != nil {
		return nil, err
	}
	stack := l.stack.StackAsync()
	if l.rxBuf == nil {
		pktSize := stack.MTU() - 20 - 8
		l.rxBuf = make([]byte, 2*pktSize)
		l.txBuf = make([]byte, 2*pktSize)
	}
	rstack := stack.StackRetrying(backoff)
	if _, err := rstack.DoResolveHardwareAddress6(ap.Addr(), 2*time.Second, 3); err != nil {
		return nil, err
	}
	var conn udp.Conn
	if err := conn.Configure(udp.ConnConfig{
		RxBuf: l.rxBuf, TxBuf: l.txBuf, RxQueueSize: 2, TxQueueSize: 2, RWBackoff: backoff, MTU: uint16(stack.MTU()),
	}); err != nil {
		return nil, err
	}
	port := l.localPort
	l.localPort++
	if err := stack.DialUDP(&conn, port, ap); err != nil {
		return nil, err
	}
	return &conn, nil
}

func (l *cywLink) tftpGet(server, filename string, dst io.Writer) (int64, error) {
	conn, err := l.dialUDP(server)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	return l.tftpClient.GetConn(conn, filename, dst)
}

func (l *cywLink) coapPost(server, path string, payload []byte, dst io.Writer) (coap.Code, int64, error) {
	conn, err := l.dialUDP(server)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	return l.coapClient.DoConn(conn, coap.POST, path, true, coap.TextPlain, payload, dst)
}

func backoff(consecutiveBackoffs uint) time.Duration {
	if consecutiveBackoffs < 5 {
		return lneto.BackoffFlagGosched
	}
	return 5 * time.Millisecond
}
