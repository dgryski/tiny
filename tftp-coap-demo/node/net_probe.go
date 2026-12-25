//go:build arduino_uno_r4_wifi

package main

import "tinygo.org/x/drivers/netlink/probe"

func initNetwork() (wifiLink, udpTransport) {
	link, dev := probe.Probe()
	return link, newNetdevTransport(dev)
}
