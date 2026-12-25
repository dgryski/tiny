//go:build xiao_esp32c3 || adafruit_esp32_feather_v2 || arduino_uno_r4_wifi

package main

import (
	"io"

	"github.com/dgryski/tiny/coap"
	"github.com/dgryski/tiny/tftp"
	"tinygo.org/x/drivers/netdev"
)

type netdevTransport struct {
	tftpClient *tftp.Client
	coapClient *coap.Client
}

func newNetdevTransport(dev netdev.Netdever) udpTransport {
	tc := tftp.New(dev)
	tc.Configure(tftpCfg)
	cc := coap.New(dev)
	cc.Configure(coapCfg)
	return &netdevTransport{tftpClient: tc, coapClient: cc}
}

func (tr *netdevTransport) tftpGet(server, filename string, dst io.Writer) (int64, error) {
	return tr.tftpClient.Get(server, filename, dst)
}

func (tr *netdevTransport) coapPost(server, path string, payload []byte, dst io.Writer) (coap.Code, int64, error) {
	return tr.coapClient.Post(server, path, coap.TextPlain, payload, dst)
}
