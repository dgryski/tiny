//go:build xiao_esp32c3 || adafruit_esp32_feather_v2 || pico2_w || arduino_uno_r4_wifi

package main

import (
	"bytes"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/dgryski/tiny/coap"
	"github.com/dgryski/tiny/tftp"
	"tinygo.org/x/drivers/netlink"
)

var (
	ssid       string
	pass       string
	tftpServer string = "192.168.1.10:6969"
	coapServer string = "192.168.1.10:5683"
)

var (
	tftpCfg = tftp.Config{Timeout: 3 * time.Second, Retries: 5, Mode: tftp.ModeOctet}
	coapCfg = coap.Config{Timeout: 2 * time.Second, Retries: 4, BlockSize: coap.BlockSize512}
)

type wifiLink interface {
	NetConnect(params *netlink.ConnectParams) error
	NetDisconnect()
	GetHardwareAddr() (net.HardwareAddr, error)
}

type udpTransport interface {
	tftpGet(server, filename string, dst io.Writer) (int64, error)
	coapPost(server, path string, payload []byte, dst io.Writer) (coap.Code, int64, error)
}

type nodeConfig struct {
	board      string
	coapPath   string
	samples    int
	intervalMS int
}

func main() {
	time.Sleep(2 * time.Second)
	println("tftp-coap-demo node starting...\r")

	link, tr := initNetwork()

	params := &netlink.ConnectParams{
		Ssid:       ssid,
		Passphrase: pass,
	}
	for {
		err := link.NetConnect(params)
		if err == nil {
			break
		}
		println("connect:", err.Error(), "retrying\r")
		time.Sleep(time.Second)
	}
	defer link.NetDisconnect()

	hw, err := link.GetHardwareAddr()
	if err != nil {
		fail("GetHardwareAddr failed", err)
	}
	macHex := formatMAC(hw)
	cfgName := macHex + ".conf"
	println("MAC:", hw.String(), "-> requesting", cfgName, "from", tftpServer, "\r")

	var cfgBuf bytes.Buffer
	n, err := tr.tftpGet(tftpServer, cfgName, &cfgBuf)
	if err != nil {
		fail("TFTP download failed", err)
	}
	println("Downloaded", cfgName, "(", n, "bytes, CRC-16/XMODEM:", formatHex16(crc16XMODEM(cfgBuf.Bytes())), ")\r")

	cfg := parseConfig(cfgBuf.String())
	if cfg.coapPath == "" {
		cfg.coapPath = "/temp/" + macHex
	}
	if cfg.samples <= 0 {
		cfg.samples = 3
	}
	if cfg.intervalMS <= 0 {
		cfg.intervalMS = 1000
	}
	println("Config: board=", cfg.board, "coap_path=", cfg.coapPath, "samples=", cfg.samples, "interval_ms=", cfg.intervalMS, "\r")

	for i := 1; i <= cfg.samples; i++ {
		payload := "sample=" + strconv.Itoa(i)
		var respBuf bytes.Buffer
		code, rn, err := tr.coapPost(coapServer, cfg.coapPath, []byte(payload), &respBuf)
		if err != nil {
			fail("CoAP POST failed", err)
		}
		println("CoAP POST", i, ":", code.String(), rn, "bytes, reply:", respBuf.String(), "\r")
		if i < cfg.samples {
			time.Sleep(time.Duration(cfg.intervalMS) * time.Millisecond)
		}
	}

	println("--- end ---\r")
	for {
		time.Sleep(time.Minute)
	}
}

func parseConfig(s string) nodeConfig {
	var cfg nodeConfig
	for len(s) > 0 {
		var line string
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			line = s[:i]
			s = s[i+1:]
		} else {
			line = s
			s = ""
		}
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		switch k {
		case "board":
			cfg.board = v
		case "coap_path":
			cfg.coapPath = v
		case "samples":
			cfg.samples, _ = strconv.Atoi(v)
		case "interval_ms":
			cfg.intervalMS, _ = strconv.Atoi(v)
		}
	}
	return cfg
}

func formatMAC(hw net.HardwareAddr) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, len(hw)*2)
	for _, b := range hw {
		out = append(out, hexDigits[b>>4], hexDigits[b&0x0f])
	}
	return string(out)
}

func formatHex16(v uint16) string {
	const hexDigits = "0123456789abcdef"
	var out [4]byte
	for i := 3; i >= 0; i-- {
		out[i] = hexDigits[v&0x0f]
		v >>= 4
	}
	return string(out[:])
}

func crc16XMODEM(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func fail(msg string, err error) {
	println("FAILED:", msg, err.Error(), "\r")
	for {
		time.Sleep(time.Second)
	}
}
