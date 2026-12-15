package natneg

import (
	"encoding/binary"
	"fmt"
	"net"
	"openpak/wfc-common/common"
	"openpak/wfc-common/logging"

	"github.com/logrusorgru/aurora/v3"
)

func (session *NATNEGSession) handleInit(conn net.PacketConn, addr net.Addr, buffer []byte, moduleName string, version byte) {
	if len(buffer) < 10 {
		logging.Error(moduleName, "Invalid packet size")
		return
	}

	portType := buffer[0]
	clientIndex := buffer[1]
	useGamePort := buffer[2]
	localIPBytes := buffer[3:7]
	localPort := binary.BigEndian.Uint16(buffer[7:9])
	gameName, err := common.GetString(buffer[9:])
	if err != nil {
		logging.Error(moduleName, "Invalid gameName")
		return
	}

	expectedSize := 9 + len(gameName) + 1
	if len(buffer) != expectedSize {
		logging.Warn(moduleName, "Stray", aurora.BrightCyan(len(buffer)-expectedSize), "bytes after packet")
	}

	localIPStr := fmt.Sprintf("%d.%d.%d.%d:%d", localIPBytes[0], localIPBytes[1], localIPBytes[2], localIPBytes[3], localPort)

	if portType > 0x03 {
		logging.Error(moduleName, "Invalid port type")
		return
	}
	if useGamePort > 1 {
		logging.Error(moduleName, "Invalid", aurora.BrightGreen("Use Game Port"), "value")
		return
	}
	if useGamePort == 0 && portType == PortTypeGamePort {
		logging.Error(moduleName, "Request uses game port but use game port is disabled")
		return
	}

	srcHost := hostOnly(addr.String())
	_, srcPort := common.IPFormatToInt(addr.String())

	sender, exists := session.Clients[clientIndex]
	if exists {
		if !sender.matchesPeerIP(addr) {
			logging.Error(moduleName, "Spoofed INIT for client index", aurora.Cyan(clientIndex), "from", aurora.Cyan(addr.String()))
			return
		}
		if sender.GameName != "" && sender.GameName != gameName {
			logging.Error(moduleName, "Game name mismatch", aurora.Cyan(sender.GameName), "!=", aurora.Cyan(gameName))
			return
		}
	} else {
		logging.Notice(moduleName, "Creating client index", aurora.Cyan(clientIndex))

		for _, other := range session.Clients {
			if other.GameName != gameName {
				logging.Error(moduleName, "Game name mismatch", aurora.Cyan(other.GameName), "!=", aurora.Cyan(gameName))
				return
			}
		}

		sender = &NATNEGClient{
			Cookie:          session.Cookie,
			Index:           clientIndex,
			ConnectingIndex: clientIndex,
			Result:          map[byte]byte{},
			NegotiateIP:     "",
			LocalIP:         "",
			ServerIP:        "",
			GameName:        gameName,
			OwnerIP:         srcHost,
			ObservedPorts:   map[byte]uint16{},
			NATClass:        common.NATClassUnknown,
		}
		session.Clients[clientIndex] = sender
	}

	// Write the init acknowledgement to the requester address
	ackHeader := createPacketHeader(version, NNInitReply, session.Cookie)
	ackHeader = append(ackHeader, portType, clientIndex)
	ackHeader = append(ackHeader, 0xff, 0xff, 0x6d, 0x16, 0xb5, 0x7d, 0xea)
	if _, err := conn.WriteTo(ackHeader, addr); err != nil {
		logging.Error(moduleName, "Error writing init acknowledgement:", err)
		return
	}

	sender.GameName = gameName
	if sender.OwnerIP == "" {
		sender.OwnerIP = srcHost
	}
	if sender.ObservedPorts == nil {
		sender.ObservedPorts = map[byte]uint16{}
	}
	sender.recordObservedPort(portType, srcPort)

	if portType != PortTypeGamePort {
		sender.NegotiateIP = addr.String()
	}
	if localPort != 0 {
		sender.LocalIP = localIPStr
	}
	if useGamePort == 0 || portType == PortTypeGamePort {
		sender.ServerIP = addr.String()
	}

	if sender.SymmetricNAT && sender.ServerIP != "" && !sender.natReportedToQR2 {
		sender.natReportedToQR2 = true
		reportNATClassFn(sender.ServerIP, sender.NATClass)
	}

	if !sender.isMapped() {
		return
	}
	// logging.Info(moduleName, "Mapped", aurora.BrightCyan(sender.NegotiateIP), aurora.BrightCyan(sender.LocalIP), aurora.BrightCyan(sender.ServerIP))

	// Send the connect requests
	session.sendConnectRequests(moduleName)
}

// recordObservedPort tracks per-portType external ports and detects symmetric / incremental NAT.
// PortTypeGamePort uses a distinct local socket when useGamePort==1, so it is only compared
// against prior observations of PortTypeGamePort itself, whereas PortTypeNATNEG1..3 share the
// negotiation socket and are compared across probe types.
func (client *NATNEGClient) recordObservedPort(portType byte, port uint16) {
	if port == 0 {
		return
	}
	if prev, ok := client.ObservedPorts[portType]; ok && prev != port {
		client.SymmetricNAT = true
		client.NATClass = common.MergeNATClass(client.NATClass, common.NATClassStrict)
		if d := int(port) - int(prev); d > 0 && d <= 64 {
			client.PortDelta = d
		} else {
			client.PortDelta = 0
		}
	}
	client.ObservedPorts[portType] = port

	if portType == PortTypeGamePort {
		return
	}
	p1, ok1 := client.ObservedPorts[PortTypeNATNEG1]
	p2, ok2 := client.ObservedPorts[PortTypeNATNEG2]
	p3, ok3 := client.ObservedPorts[PortTypeNATNEG3]

	if ok1 && ok2 && p1 != p2 {
		client.SymmetricNAT = true
		client.NATClass = common.MergeNATClass(client.NATClass, common.NATClassStrict)
		d1 := int(p2) - int(p1)
		if ok3 {
			d2 := int(p3) - int(p2)
			if d1 == d2 && d1 > 0 && d1 <= 64 {
				client.PortDelta = d1
			} else {
				client.PortDelta = 0
			}
		} else if d1 > 0 && d1 <= 64 {
			client.PortDelta = d1
		}
	} else if ok2 && ok3 && p2 != p3 {
		client.SymmetricNAT = true
		client.NATClass = common.MergeNATClass(client.NATClass, common.NATClassStrict)
		if d := int(p3) - int(p2); d > 0 && d <= 64 {
			client.PortDelta = d
		} else {
			client.PortDelta = 0
		}
	} else if ok1 && ok3 && p1 != p3 {
		client.SymmetricNAT = true
		client.NATClass = common.MergeNATClass(client.NATClass, common.NATClassStrict)
		if d := int(p3) - int(p1); d > 0 && d <= 64 {
			client.PortDelta = d
		} else {
			client.PortDelta = 0
		}
	}
}
