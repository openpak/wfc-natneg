package natneg

import (
	"encoding/binary"
	"net"
	"openpak/wfc-common/common"
	"openpak/wfc-common/logging"
	"time"

	"github.com/logrusorgru/aurora/v3"
)

func (session *NATNEGSession) sendConnectRequests(moduleName string) {
	for id, sender := range session.Clients {
		if !sender.isMapped() || sender.ConnectingIndex != id {
			continue
		}

		for destID, destination := range session.Clients {
			if id == destID || !destination.isMapped() || destination.ConnectingIndex != destID {
				continue
			}

			if _, done := sender.Result[destID]; done {
				continue
			}
			if _, hasResult := destination.Result[id]; hasResult {
				continue
			}

			logging.Notice(moduleName, "Exchange connect requests between", aurora.BrightCyan(id), "and", aurora.BrightCyan(destID))
			sender.ConnectingIndex = destID
			sender.ConnectAck = false
			destination.ConnectingIndex = id
			destination.ConnectAck = false

			go session.retryConnect(natnegConn, sender, destination)
			// A client has one ConnectingIndex. Pair the rest after reports.
			break
		}
	}
}

func (session *NATNEGSession) retryConnect(conn net.PacketConn, a, b *NATNEGClient) {
	for !inShutdown.Load() && session.sendPending(conn, a, b) {
		time.Sleep(500 * time.Millisecond)
	}
}

func (session *NATNEGSession) sendPending(conn net.PacketConn, a, b *NATNEGClient) bool {
	session.mutex.RLock()
	defer session.mutex.RUnlock()
	if !session.Open {
		return false
	}
	sent := false
	if !b.ConnectAck && b.ConnectingIndex == a.Index {
		a.sendConnectRequestPacket(conn, b, session.Version)
		sent = true
	}
	if !a.ConnectAck && a.ConnectingIndex == b.Index {
		b.sendConnectRequestPacket(conn, a, session.Version)
		sent = true
	}
	return sent
}

func (client *NATNEGClient) sendConnectRequestPacket(conn net.PacketConn, destination *NATNEGClient, version byte) {
	connectHeader := createPacketHeader(version, NNConnectRequest, destination.Cookie)
	connectHeader = append(connectHeader, common.IPFormatBytes(client.ServerIP)...)
	_, port := common.IPFormatToInt(client.ServerIP)
	connectHeader = binary.BigEndian.AppendUint16(connectHeader, port)
	// Two bytes: "gotyourdata" and "finished"
	connectHeader = append(connectHeader, 0x42, 0x00)

	destIPAddr, err := net.ResolveUDPAddr("udp", destination.NegotiateIP)
	common.ShouldNotError(err)
	_, _ = conn.WriteTo(connectHeader, destIPAddr)
}

func (session *NATNEGSession) handleConnectReply(conn net.PacketConn, addr net.Addr, buffer []byte, moduleName string, version byte) {
	common.MaybeUnused(conn, addr, buffer, moduleName, version)

	if len(buffer) < 2 {
		return
	}
	// portType := buffer[0]
	clientIndex := buffer[1]
	// useGamePort := buffer[2]
	// localIPBytes := buffer[3:7]

	if client, exists := session.Clients[clientIndex]; exists {
		client.ConnectAck = true
	}
}
