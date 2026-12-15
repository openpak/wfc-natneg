package natneg

import (
	"encoding/binary"
	"net"
	"openpak/wfc-common/common"
	"sync"
	"testing"
	"time"
)

type recordedPacket struct {
	addr net.Addr
	data []byte
}

type mockPacketConn struct {
	mu      sync.Mutex
	packets []recordedPacket
}

func (m *mockPacketConn) ReadFrom([]byte) (int, net.Addr, error) { return 0, nil, net.ErrClosed }
func (m *mockPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(p))
	copy(cp, p)
	m.packets = append(m.packets, recordedPacket{addr: addr, data: cp})
	return len(p), nil
}
func (m *mockPacketConn) Close() error                       { return nil }
func (m *mockPacketConn) LocalAddr() net.Addr                { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27901} }
func (m *mockPacketConn) SetDeadline(time.Time) error        { return nil }
func (m *mockPacketConn) SetReadDeadline(time.Time) error    { return nil }
func (m *mockPacketConn) SetWriteDeadline(time.Time) error   { return nil }

func testUDPSocket(t *testing.T) net.PacketConn {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func makeInitBody(portType, clientIndex, useGamePort byte, gameName string) []byte {
	body := []byte{portType, clientIndex, useGamePort, 192, 168, 1, 10, 0x27, 0x10}
	body = append(body, []byte(gameName)...)
	body = append(body, 0)
	return body
}

func TestUnknownAndServerOpcodesDoNotSquatSessions(t *testing.T) {
	server := testUDPSocket(t)
	clientAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 40000}

	mutex.Lock()
	sessions = map[uint32]*NATNEGSession{}
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		sessions = map[uint32]*NATNEGSession{}
		mutex.Unlock()
	})

	opcodes := []byte{
		0xFF,
		NNInitReply,
		NNErtTestRequest,
		NNConnectRequest,
		NNBackupTestReply,
		NNAddressCheckReply,
		NNReportReply,
		NNPreInitReply,
		NNConnectReply,
		NNReportRequest,
	}

	for i, op := range opcodes {
		cookie := uint32(0x1000 + i)
		pkt := createPacketHeader(3, op, cookie)
		pkt = append(pkt, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		waitGroup.Add(1)
		handleConnection(server, clientAddr, pkt)

		mutex.RLock()
		_, exists := sessions[cookie]
		mutex.RUnlock()
		if exists {
			t.Fatalf("opcode 0x%02x created a session for cookie 0x%x", op, cookie)
		}
	}
}

func TestInitPeerOwnershipAndSymmetricPortDelta(t *testing.T) {
	server := &mockPacketConn{}
	origReportNAT := reportNATClassFn
	var reportedIP, reportedClass string
	reportNATClassFn = func(ip, natClass string) {
		reportedIP = ip
		reportedClass = natClass
	}
	t.Cleanup(func() { reportNATClassFn = origReportNAT })

	s := &NATNEGSession{
		Open:    true,
		Version: 3,
		Cookie:  0xCAFE0001,
		Clients: map[byte]*NATNEGClient{},
	}

	legit1 := &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 30000}
	legit2 := &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 30002}
	legit3 := &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 30004}
	attacker := &net.UDPAddr{IP: net.ParseIP("203.0.113.99"), Port: 55555}

	s.handleInit(server, legit1, makeInitBody(PortTypeNATNEG1, 0, 0, "mariokartwii"), "test", 3)
	if s.Clients[0] == nil || s.Clients[0].OwnerIP != "198.51.100.1" {
		t.Fatalf("client 0 not initialized properly: %+v", s.Clients[0])
	}

	// Spoofed INIT from another IP must not overwrite slot 0.
	s.handleInit(server, attacker, makeInitBody(PortTypeNATNEG2, 0, 0, "mariokartwii"), "test", 3)
	if s.Clients[0].NegotiateIP != legit1.String() || s.Clients[0].SymmetricNAT {
		t.Fatalf("spoofed INIT modified client 0: %+v", s.Clients[0])
	}

	// Incremental external ports across NATNEG1 -> NATNEG2 -> NATNEG3 (+2 delta).
	s.handleInit(server, legit2, makeInitBody(PortTypeNATNEG2, 0, 0, "mariokartwii"), "test", 3)
	s.handleInit(server, legit3, makeInitBody(PortTypeNATNEG3, 0, 0, "mariokartwii"), "test", 3)

	c := s.Clients[0]
	if !c.SymmetricNAT {
		t.Fatal("expected symmetric NAT detection")
	}
	if c.PortDelta != 2 {
		t.Fatalf("PortDelta = %d, want 2", c.PortDelta)
	}
	if c.NATClass != common.NATClassStrict {
		t.Fatalf("NATClass = %q, want strict", c.NATClass)
	}
	if reportedClass != common.NATClassStrict || reportedIP != legit2.String() {
		t.Fatalf("expected QR2 NAT class callback (strict), got (%q, %q)", reportedIP, reportedClass)
	}

	// Verify normal game-port vs NATNEG1 different sockets (useGamePort==1) does NOT trigger false symmetric NAT.
	s2 := &NATNEGSession{Open: true, Version: 3, Cookie: 0xCAFE0002, Clients: map[byte]*NATNEGClient{}}
	gameSock := &net.UDPAddr{IP: net.ParseIP("198.51.100.5"), Port: 41000}
	negSock := &net.UDPAddr{IP: net.ParseIP("198.51.100.5"), Port: 42000}
	s2.handleInit(server, negSock, makeInitBody(PortTypeNATNEG1, 0, 1, "mariokartwii"), "test", 3)
	s2.handleInit(server, negSock, makeInitBody(PortTypeNATNEG2, 0, 1, "mariokartwii"), "test", 3)
	s2.handleInit(server, gameSock, makeInitBody(PortTypeGamePort, 0, 1, "mariokartwii"), "test", 3)
	if s2.Clients[0].SymmetricNAT {
		t.Fatalf("distinct game port and natneg port falsely flagged as symmetric NAT: %+v", s2.Clients[0])
	}
}

func TestConnectReplyOwnershipAndPortDeltaPrediction(t *testing.T) {
	server, left, right := testUDPSocket(t), testUDPSocket(t), testUDPSocket(t)
	a := &NATNEGClient{
		Cookie:          0x1234,
		Index:           0,
		ConnectingIndex: 1,
		ServerIP:        "198.51.100.1:20000",
		NegotiateIP:     left.LocalAddr().String(),
		OwnerIP:         "127.0.0.1",
		PortDelta:       3,
	}
	b := &NATNEGClient{
		Cookie:          0x1234,
		Index:           1,
		ConnectingIndex: 0,
		ServerIP:        "198.51.100.2:21000",
		NegotiateIP:     right.LocalAddr().String(),
		OwnerIP:         "127.0.0.1",
	}
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x1234, Clients: map[byte]*NATNEGClient{0: a, 1: b}}

	// Port-delta prediction: b should receive a's predicted port 20003.
	if !s.sendPending(server, a, b) {
		t.Fatal("expected connect packets sent")
	}
	buf := make([]byte, 64)
	right.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := right.ReadFrom(buf)
	if err != nil || n != 20 {
		t.Fatalf("failed to read connect request: n=%d err=%v", n, err)
	}
	gotPort := binary.BigEndian.Uint16(buf[16:18])
	if gotPort != 20003 {
		t.Fatalf("predicted port = %d, want 20003", gotPort)
	}

	// Spoofed CONNECT_ACK from wrong IP must be ignored.
	spoofAddr := &net.UDPAddr{IP: net.ParseIP("203.0.113.77"), Port: 12345}
	s.handleConnectReply(server, spoofAddr, []byte{0, 0}, "test", 3)
	if a.ConnectAck {
		t.Fatal("spoofed CONNECT_ACK accepted")
	}

	// Legit CONNECT_ACK from owning IP must succeed.
	s.handleConnectReply(server, left.LocalAddr(), []byte{0, 0}, "test", 3)
	if !a.ConnectAck {
		t.Fatal("legitimate CONNECT_ACK ignored")
	}
}

func TestReportParsingOwnershipAndQR2Forwarding(t *testing.T) {
	server := &mockPacketConn{}

	origProc := processNATNEGReportFn
	origNat := reportNATClassFn
	var gotRes byte
	var gotIP1, gotIP2, gotNat1, gotNat2 string
	var singleCalls int
	processNATNEGReportFn = func(result byte, ip1, ip2, nat1, nat2 string) {
		gotRes, gotIP1, gotIP2, gotNat1, gotNat2 = result, ip1, ip2, nat1, nat2
	}
	reportNATClassFn = func(ip, natClass string) {
		singleCalls++
	}
	t.Cleanup(func() {
		processNATNEGReportFn = origProc
		reportNATClassFn = origNat
	})

	a := &NATNEGClient{
		Cookie:          0x5555,
		Index:           0,
		ConnectingIndex: 1,
		Result:          map[byte]byte{},
		OwnerIP:         "198.51.100.1",
		ServerIP:        "198.51.100.1:20001",
		NegotiateIP:     "198.51.100.1:20001",
		LocalIP:         "192.168.1.2:20001",
	}
	b := &NATNEGClient{
		Cookie:          0x5555,
		Index:           1,
		ConnectingIndex: 0,
		Result:          map[byte]byte{},
		OwnerIP:         "198.51.100.2",
		ServerIP:        "198.51.100.2:20002",
		NegotiateIP:     "198.51.100.2:20002",
		LocalIP:         "192.168.1.3:20002",
	}
	s := &NATNEGSession{Open: true, Version: 3, Cookie: 0x5555, Clients: map[byte]*NATNEGClient{0: a, 1: b}}

	// Spoofed report for client 0 from wrong IP must be ignored.
	spoofBuf := []byte{0, 0, 0, 0, 0, 0, NATTypeSymmetric, 0, 0, 0, NATMappingIncremental}
	s.handleReport(server, &net.UDPAddr{IP: net.ParseIP("203.0.113.88"), Port: 9999}, spoofBuf, "test", 3)
	if len(a.Result) != 0 || a.NATClass != "" {
		t.Fatalf("spoofed report mutated client 0: %+v", a)
	}

	// Wii big-endian report from client 0: Symmetric (5) + Incremental (3), failed (0).
	wiiBuf := []byte{0, 0, 0, 0, 0, 0, NATTypeSymmetric, 0, 0, 0, NATMappingIncremental}
	s.handleReport(server, &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 20001}, wiiBuf, "test", 3)
	if a.NATClass != common.NATClassStrict {
		t.Fatalf("client 0 NATClass = %q, want strict", a.NATClass)
	}
	if singleCalls != 1 {
		t.Fatalf("expected 1 single-side NAT report call, got %d", singleCalls)
	}

	// DS little-endian report from client 1: FullCone (2) + Consistent (2), success (1).
	dsBuf := []byte{0, 1, 1, NATTypeFullCone, 0, 0, 0, NATMappingConsistent, 0, 0, 0}
	s.handleReport(server, &net.UDPAddr{IP: net.ParseIP("198.51.100.2"), Port: 20002}, dsBuf, "test", 3)
	if b.NATClass != common.NATClassOpen {
		t.Fatalf("client 1 NATClass = %q, want open", b.NATClass)
	}
	if gotRes != 0 || gotIP1 != b.ServerIP || gotIP2 != a.ServerIP || gotNat1 != common.NATClassOpen || gotNat2 != common.NATClassStrict {
		t.Fatalf("unexpected QR2 NATNEG report: res=%d ip1=%q ip2=%q nat1=%q nat2=%q", gotRes, gotIP1, gotIP2, gotNat1, gotNat2)
	}
}

func TestCloseSessionNotifiesUnpairedWaitingPeer(t *testing.T) {
	server, waiter := testUDPSocket(t), testUDPSocket(t)
	origConn := natnegConn
	natnegConn = server
	t.Cleanup(func() { natnegConn = origConn })

	// Peer 0 sent NATNEG1 init (NegotiateIP set), never mapped ServerIP, never paired (ConnectingIndex == Index).
	peer := &NATNEGClient{
		Cookie:          0x7777,
		Index:           0,
		ConnectingIndex: 0,
		Result:          map[byte]byte{},
		NegotiateIP:     waiter.LocalAddr().String(),
		ServerIP:        "",
	}
	s := &NATNEGSession{
		Open:    true,
		Version: 3,
		Cookie:  0x7777,
		Clients: map[byte]*NATNEGClient{0: peer},
	}

	closeSession("test", s)

	buf := make([]byte, 64)
	waiter.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := waiter.ReadFrom(buf)
	if err != nil {
		t.Fatalf("waiting peer was not notified on closeSession: %v", err)
	}
	if n < 12 || buf[7] != NNReportReply {
		t.Fatalf("expected NNReportReply cancel packet, got len=%d cmd=0x%02x", n, buf[7])
	}
}
