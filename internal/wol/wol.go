package wol

import (
	"errors"
	"fmt"
	"net"
)

var ErrInvalidMAC = errors.New("alamat MAC tidak valid")

// BuildMagicPacket constructs a 102-byte Wake-on-LAN magic packet.
func BuildMagicPacket(mac net.HardwareAddr) ([]byte, error) {
	if len(mac) != 6 {
		return nil, ErrInvalidMAC
	}
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(pkt[6+i*6:], mac)
	}
	return pkt, nil
}

// SendMagicPacket sends a Wake-on-LAN UDP magic packet to broadcastAddr (e.g. "255.255.255.255:9").
func SendMagicPacket(macStr, broadcastAddr string) error {
	mac, err := net.ParseMAC(macStr)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMAC, err)
	}
	pkt, err := BuildMagicPacket(mac)
	if err != nil {
		return err
	}
	if broadcastAddr == "" {
		broadcastAddr = "255.255.255.255:9"
	}
	raddr, err := net.ResolveUDPAddr("udp4", broadcastAddr)
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		return err
	}
	defer conn.Close()

	_, err = conn.Write(pkt)
	return err
}
