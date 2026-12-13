package natneg

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestConnectDatagramsAndRetry(t *testing.T) {
	socket := func() net.PacketConn {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	server, left, right := socket(), socket(), socket()
	a := &NATNEGClient{Index: 1, ConnectingIndex: 2, ServerIP: "192.0.2.1:20001", NegotiateIP: left.LocalAddr().String()}
	b := &NATNEGClient{Index: 2, ConnectingIndex: 1, ServerIP: "192.0.2.2:20002", NegotiateIP: right.LocalAddr().String()}
	s := &NATNEGSession{Open: true, Version: 3, Clients: map[byte]*NATNEGClient{1: a, 2: b}}
	read := func(c net.PacketConn, port uint16) {
		t.Helper()
		buf := make([]byte, 64)
		c.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := c.ReadFrom(buf)
		if err != nil || n != 20 || buf[7] != NNConnectRequest || binary.BigEndian.Uint16(buf[16:18]) != port {
			t.Fatalf("wrong peer advertisement %x %v", buf[:n], err)
		}
	}
	if !s.sendPending(server, a, b) {
		t.Fatal("no pair")
	}
	read(left, 20002)
	read(right, 20001)
	s.handleConnectReply(server, left.LocalAddr(), nil, "lab", 3)
	s.handleConnectReply(server, left.LocalAddr(), []byte{0, 1}, "lab", 3)
	if !s.sendPending(server, a, b) {
		t.Fatal("missing retry")
	}
	read(right, 20001)
	left.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, _, err := left.ReadFrom(make([]byte, 64)); err == nil {
		t.Fatal("retried acknowledged side")
	}
	s.handleConnectReply(server, right.LocalAddr(), []byte{0, 2}, "lab", 3)
	if s.sendPending(server, a, b) {
		t.Fatal("continued after both ACKs")
	}
}
