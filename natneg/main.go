package natneg

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"net"
	"openpak/wfc-common/common"
	"openpak/wfc-common/httplog"
	"openpak/wfc-common/logging"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/logrusorgru/aurora/v3"
)

const (
	NNInitRequest         = 0x00
	NNInitReply           = 0x01
	NNErtTestRequest      = 0x02
	NNErtTestReply        = 0x03
	NNStateUpdate         = 0x04
	NNConnectRequest      = 0x05
	NNConnectReply        = 0x06
	NNConnectPing         = 0x07
	NNBackupTestRequest   = 0x08
	NNBackupTestReply     = 0x09
	NNAddressCheckRequest = 0x0A
	NNAddressCheckReply   = 0x0B
	NNNatifyRequest       = 0x0C
	NNReportRequest       = 0x0D
	NNReportReply         = 0x0E
	NNPreInitRequest      = 0x0F
	NNPreInitReply        = 0x10

	// Port type
	PortTypeGamePort = 0x00
	PortTypeNATNEG1  = 0x01
	PortTypeNATNEG2  = 0x02
	PortTypeNATNEG3  = 0x03

	// NAT type
	NATTypeNoNat              = 0x00
	NATTypeFirewallOnly       = 0x01
	NATTypeFullCone           = 0x02
	NATTypeRestrictedCone     = 0x03
	NATTypePortRestrictedCone = 0x04
	NATTypeSymmetric          = 0x05
	NATTypeUnknown            = 0x06

	// NAT mapping scheme
	NATMappingUnknown           = 0x00
	NATMappingSamePrivatePublic = 0x01
	NATMappingConsistent        = 0x02
	NATMappingIncremental       = 0x03
	NATMappingMixed             = 0x04
)

type NATNEGSession struct {
	Open    bool
	Version byte
	Cookie  uint32
	mutex   sync.RWMutex
	Clients map[byte]*NATNEGClient
}

type NATNEGClient struct {
	Cookie           uint32
	Index            byte
	ConnectingIndex  byte
	ConnectAck       bool
	Result           map[byte]byte
	NegotiateIP      string
	LocalIP          string
	ServerIP         string
	GameName         string
	OwnerIP          string
	ObservedPorts    map[byte]uint16
	PortDelta        int
	SymmetricNAT     bool
	NATClass         string
	natReportedToQR2 bool
}

var (
	sessions   = map[uint32]*NATNEGSession{}
	mutex      = sync.RWMutex{}
	natnegConn net.PacketConn

	inShutdown atomic.Bool
	waitGroup  = sync.WaitGroup{}
)

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()

	address := *config.GameSpyAddress + ":27901"
	// WFC_PROXY_LISTEN: also take datagrams relayed by wfc-front, framed with the player's real
	// address (PROXY v2, prds#149); replies to those players go back through the relay.
	conn, err := common.ListenGameUDP(address, os.Getenv("WFC_PROXY_LISTEN"))
	if err != nil {
		panic(err)
	}

	natnegConn = conn
	inShutdown.Store(false)

	if reload {
		// Load state
		file, err := os.Open("state/natneg_sessions.gob")
		if err != nil {
			panic(err)
		}
		defer func() {
			common.ShouldNotError(file.Close())
		}()

		decoder := gob.NewDecoder(file)
		common.ShouldNotError(decoder.Decode(&sessions))

		for _, session := range sessions {
			cur := session
			time.AfterFunc(30*time.Second, func() {
				closeSession("NATNEG:"+fmt.Sprintf("%08x", cur.Cookie), cur)
			})
		}

		logging.Notice("NATNEG", "Loaded", aurora.Cyan(len(sessions)), "sessions")
	}

	waitGroup.Add(1)

	go func() {
		defer waitGroup.Done()

		// Close the listener when the application closes.
		defer func() {
			_ = conn.Close()
		}()
		logging.Notice("NATNEG", "Listening on", aurora.BrightCyan(address))

		for {
			if inShutdown.Load() {
				return
			}

			buffer := make([]byte, 1024)
			size, addr, err := conn.ReadFrom(buffer)
			if err != nil {
				continue
			}

			waitGroup.Add(1)

			go handleConnection(conn, addr, buffer[:size])
		}
	}()
}

func Shutdown() {
	inShutdown.Store(true)
	common.ShouldNotError(natnegConn.Close())
	waitGroup.Wait()

	// Save state
	mutex.Lock()
	defer mutex.Unlock()

	file, err := os.OpenFile("state/natneg_sessions.gob", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		panic(err)
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	encoder := gob.NewEncoder(file)
	common.ShouldNotError(encoder.Encode(sessions))

	logging.Notice("NATNEG", "Saved", aurora.Cyan(len(sessions)), "sessions")
}

func handleConnection(conn net.PacketConn, addr net.Addr, buffer []byte) {
	defer waitGroup.Done()

	// Validate the packet magic
	if len(buffer) < 12 || !bytes.Equal(buffer[:6], []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2}) {
		httplog.Command("natneg", "header", "invalid", time.Now())
		logging.Error("NATNEG:"+addr.String(), "Invalid packet header")
		return
	}

	// Parse the NATNEG header
	// fd fc 1e 66 6a b2 - Packet Magic
	// xx                - Version
	// xx                - Packet Type / Command
	// xx xx xx xx       - Cookie

	version := buffer[6]
	command := buffer[7]
	cookie := binary.BigEndian.Uint32(buffer[8:12])

	moduleName := "NATNEG:" + fmt.Sprintf("%08x/", cookie) + addr.String()

	start, result := time.Now(), "ok"
	defer func() { httplog.Command("natneg", commandName(command), result, start) }()

	var session *NATNEGSession

	switch command {
	case NNInitRequest, NNPreInitRequest:
		mutex.Lock()
		var exists bool
		session, exists = sessions[cookie]
		if !exists {
			logging.Info(moduleName, "Creating session")
			session = &NATNEGSession{
				Open:    true,
				Version: version,
				Cookie:  cookie,
				mutex:   sync.RWMutex{},
				Clients: map[byte]*NATNEGClient{},
			}
			sessions[cookie] = session

			// Session has TTL of 30 seconds
			time.AfterFunc(30*time.Second, func() {
				closeSession(moduleName, session)
			})
		}
		mutex.Unlock()

		if session.Version != version {
			result = "version_mismatch"
			logging.Error(moduleName, "Version mismatch")
			return
		}

		session.mutex.Lock()
		defer session.mutex.Unlock()

	case NNConnectReply, NNReportRequest:
		mutex.RLock()
		session = sessions[cookie]
		mutex.RUnlock()
		if session == nil {
			result = "no_session"
			logging.Warn(moduleName, "Received", aurora.Yellow(commandName(command)), "for unknown session")
			return
		}

		if session.Version != version {
			result = "version_mismatch"
			logging.Error(moduleName, "Version mismatch")
			return
		}

		session.mutex.Lock()
		defer session.mutex.Unlock()
		if !session.Open {
			result = "closed"
			return
		}

	case NNInitReply, NNErtTestRequest, NNConnectRequest, NNBackupTestReply, NNAddressCheckReply, NNReportReply, NNPreInitReply:
		result = "server_command"
		logging.Warn(moduleName, "Received server command:", aurora.Yellow(commandName(command)))
		return

	case NNErtTestReply, NNStateUpdate, NNConnectPing, NNBackupTestRequest, NNAddressCheckRequest, NNNatifyRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow(commandName(command)))
		return

	default:
		result = "unknown"
		logging.Error(moduleName, "Received unknown command type:", aurora.Cyan(command))
		return
	}

	switch command {
	case NNInitRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_INIT"))
		session.handleInit(conn, addr, buffer[12:], moduleName, version)

	case NNConnectReply:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_CONNECT_ACK"))
		session.handleConnectReply(conn, addr, buffer[12:], moduleName, version)

	case NNReportRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_REPORT"))
		session.handleReport(conn, addr, buffer[12:], moduleName, version)

	case NNPreInitRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_PREINIT"))
		session.handlePreinit(conn, addr, buffer[12:], moduleName, version)
	}
}

func closeSession(moduleName string, session *NATNEGSession) {
	mutex.Lock()
	if inShutdown.Load() {
		mutex.Unlock()
		return
	}

	delete(sessions, session.Cookie)
	mutex.Unlock()

	session.mutex.Lock()
	defer session.mutex.Unlock()
	session.Open = false

	// Disconnect each waiting or active client so TTL expiry never leaves peers hung.
	for _, client := range session.Clients {
		if client.ConnectingIndex == client.Index && len(client.Result) > 0 {
			continue
		}

		target := client.NegotiateIP
		if target == "" {
			target = client.ServerIP
		}
		if target == "" || natnegConn == nil {
			continue
		}

		logging.Info(moduleName, "Disconnecting client", aurora.Cyan(client.Index))
		// Send report ack, which will cause the client to cancel
		reportAck := createPacketHeader(session.Version, NNReportReply, session.Cookie)
		reportAck = append(reportAck, 0x00, client.Index, 0x00)
		reportAck = append(reportAck, 0x00, 0x00, 0x00, 0x06, 0x00, 0x00)

		addr, err := net.ResolveUDPAddr("udp", target)
		if err != nil {
			logging.Error(moduleName, "Invalid client address on close:", err)
			continue
		}

		_, _ = natnegConn.WriteTo(reportAck, addr)
	}

	logging.Info(moduleName, "Deleted session")
}

func hostOnly(addr string) string {
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return strings.Trim(addr, "[]")
}

func sameIP(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ipA := net.ParseIP(a)
	ipB := net.ParseIP(b)
	if ipA != nil && ipB != nil {
		return ipA.Equal(ipB)
	}
	return a == b
}

func (client *NATNEGClient) matchesPeerIP(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	srcHost := hostOnly(addr.String())
	if srcHost == "" {
		return false
	}
	expected := client.OwnerIP
	if expected == "" {
		expected = hostOnly(client.NegotiateIP)
	}
	if expected == "" {
		expected = hostOnly(client.ServerIP)
	}
	if expected == "" {
		return true
	}
	return sameIP(expected, srcHost)
}

func getPortTypeName(portType byte) string {
	switch portType {
	default:
		return fmt.Sprintf("Unknown (0x%02x)", portType)

	case PortTypeGamePort:
		return "GamePort"

	case PortTypeNATNEG1:
		return "NATNEG1"

	case PortTypeNATNEG2:
		return "NATNEG2"

	case PortTypeNATNEG3:
		return "NATNEG3"
	}
}

var _ = common.MaybeUnused(getPortTypeName)

func (client *NATNEGClient) isMapped() bool {
	if client.NegotiateIP == "" || client.ServerIP == "" {
		return false
	}

	return true
}

func createPacketHeader(version byte, command byte, cookie uint32) []byte {
	header := []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2, version, command}
	return binary.BigEndian.AppendUint32(header, cookie)
}

// commandName is the log name of a NATNEG command byte; unrecognised ones all log as "unknown".
func commandName(c byte) string {
	switch c {
	case NNInitRequest:
		return "init"
	case NNInitReply:
		return "init_ack"
	case NNErtTestRequest:
		return "ert_test"
	case NNErtTestReply:
		return "ert_ack"
	case NNStateUpdate:
		return "state_update"
	case NNConnectRequest:
		return "connect"
	case NNConnectReply:
		return "connect_ack"
	case NNConnectPing:
		return "connect_ping"
	case NNBackupTestRequest:
		return "backup_test"
	case NNBackupTestReply:
		return "backup_ack"
	case NNAddressCheckRequest:
		return "address_check"
	case NNAddressCheckReply:
		return "address_reply"
	case NNNatifyRequest:
		return "natify"
	case NNReportRequest:
		return "report"
	case NNReportReply:
		return "report_ack"
	case NNPreInitRequest:
		return "preinit"
	case NNPreInitReply:
		return "preinit_ack"
	}
	return "unknown"
}
