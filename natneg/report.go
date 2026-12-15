package natneg

import (
	"encoding/binary"
	"fmt"
	"net"
	"openpak/wfc-common/common"
	"openpak/wfc-common/logging"
	qr2 "openpak/wfc-common/qr2client"

	"github.com/logrusorgru/aurora/v3"
)

var (
	processNATNEGReportFn = qr2.ProcessNATNEGReportWithNAT
	reportNATClassFn      = qr2.ReportNATClass
)

func parseReportEnum(b []byte, maxVal uint32) (byte, bool) {
	if len(b) >= 4 {
		le := binary.LittleEndian.Uint32(b[:4])
		be := binary.BigEndian.Uint32(b[:4])
		if le == 0 && be == 0 {
			return 0, true
		}
		if be <= maxVal && le > maxVal {
			return byte(be), true
		}
		if le <= maxVal && be > maxVal {
			return byte(le), true
		}
		return 0, false
	}
	if len(b) >= 1 && uint32(b[0]) <= maxVal {
		return b[0], true
	}
	return 0, false
}

func classifyNAT(natType, mappingScheme byte, natTypeOK, mappingOK bool, localIP, serverIP string, symmetricObserved bool) string {
	if symmetricObserved {
		return common.NATClassStrict
	}
	if natTypeOK && natType == NATTypeSymmetric {
		return common.NATClassStrict
	}
	if mappingOK && (mappingScheme == NATMappingIncremental || mappingScheme == NATMappingMixed) {
		return common.NATClassStrict
	}
	if natTypeOK {
		switch natType {
		case NATTypePortRestrictedCone, NATTypeRestrictedCone:
			return common.NATClassModerate
		case NATTypeFullCone, NATTypeFirewallOnly:
			return common.NATClassOpen
		case NATTypeNoNat:
			if mappingOK && (mappingScheme == NATMappingSamePrivatePublic || mappingScheme == NATMappingConsistent) {
				return common.NATClassOpen
			}
			if localIP != "" && serverIP != "" && sameIP(hostOnly(localIP), hostOnly(serverIP)) {
				return common.NATClassOpen
			}
			// Zero-filled NN_REPORT from clients that did not run NATify: fail-open as unknown.
			return common.NATClassUnknown
		}
	}
	if mappingOK {
		switch mappingScheme {
		case NATMappingSamePrivatePublic:
			return common.NATClassOpen
		case NATMappingConsistent:
			return common.NATClassModerate
		}
	}
	return common.NATClassUnknown
}

func (session *NATNEGSession) handleReport(conn net.PacketConn, addr net.Addr, buffer []byte, _moduleName string, version byte) {
	if len(buffer) < 9 {
		invalidReports.Add(1)
		logging.Error(_moduleName, "Invalid packet size")
		return
	}

	// portType := buffer[0]
	clientIndex := buffer[1]
	result := buffer[2]
	natType, natTypeOK := parseReportEnum(buffer[3:7], NATTypeUnknown)
	var mappingScheme byte
	var mappingOK bool
	if len(buffer) >= 11 {
		mappingScheme, mappingOK = parseReportEnum(buffer[7:11], NATMappingMixed)
	} else {
		mappingScheme, mappingOK = parseReportEnum(buffer[7:8], NATMappingMixed)
	}

	moduleName := "NATNEG:" + fmt.Sprintf("%08x/", session.Cookie) + addr.String()

	client, exists := session.Clients[clientIndex]
	if exists && !client.matchesPeerIP(addr) {
		logging.Error(moduleName, "Spoofed REPORT for client index", aurora.Cyan(clientIndex), "from", aurora.Cyan(addr.String()))
		return
	}

	response := createPacketHeader(version, NNReportReply, session.Cookie)
	response = append(response, buffer[:9]...)
	response[14] = 0
	_, _ = conn.WriteTo(response, addr)

	logging.Notice(moduleName, "Report from", aurora.BrightCyan(clientIndex), "result:", aurora.Cyan(result))

	if exists {
		reportedClass := classifyNAT(natType, mappingScheme, natTypeOK, mappingOK, client.LocalIP, client.ServerIP, client.SymmetricNAT)
		client.NATClass = common.MergeNATClass(client.NATClass, reportedClass)

		connecting := session.Clients[client.ConnectingIndex]
		if connecting == nil || client.ConnectingIndex == clientIndex {
			if client.NATClass != common.NATClassUnknown && client.ServerIP != "" && !client.natReportedToQR2 {
				client.natReportedToQR2 = true
				reportNATClassFn(client.ServerIP, client.NATClass)
			}
			return
		}
		if result == 1 {
			successes.Add(1)
		} else {
			failures.Add(1)
		}
		client.Result[client.ConnectingIndex] = result
		client.ConnectingIndex = clientIndex
		client.ConnectAck = false

		if otherResult, hasResult := connecting.Result[clientIndex]; hasResult {
			if otherResult != 1 {
				result = otherResult
			}
			client.natReportedToQR2 = true
			connecting.natReportedToQR2 = true
			processNATNEGReportFn(result, client.ServerIP, connecting.ServerIP, client.NATClass, connecting.NATClass)
		} else if client.NATClass != common.NATClassUnknown && client.ServerIP != "" && !client.natReportedToQR2 {
			client.natReportedToQR2 = true
			reportNATClassFn(client.ServerIP, client.NATClass)
		}
	}

	// Send remaining requests
	session.sendConnectRequests(moduleName)
}
