//go:build xiao_esp32c3 || adafruit_esp32_feather_v2

package main

import (
	"tinygo.org/x/drivers/netdev"
	esplink "tinygo.org/x/espradio/netlink"
)

func initNetwork() (wifiLink, udpTransport) {
	link := &esplink.Esplink{}
	netdev.UseNetdev(link)
	return link, newNetdevTransport(link)
}
