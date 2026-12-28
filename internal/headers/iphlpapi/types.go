// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package iphlpapi

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"golang.org/x/sys/windows"
)

// MIB_TCPROW_OWNER_PID structure for IPv4.
// https://learn.microsoft.com/en-us/windows/win32/api/tcpmib/ns-tcpmib-mib_tcprow_owner_pid
//
//nolint:unused
type MIB_TCPROW_OWNER_PID struct {
	dwState      MIB_TCP_STATE
	dwLocalAddr  BigEndianUint32
	dwLocalPort  BigEndianUint32
	dwRemoteAddr BigEndianUint32
	dwRemotePort BigEndianUint32
	dwOwningPid  uint32
}

// MIB_TCP6ROW_OWNER_PID structure for IPv6.
// https://learn.microsoft.com/en-us/windows/win32/api/tcpmib/ns-tcpmib-mib_tcp6row_owner_pid
//
//nolint:unused
type MIB_TCP6ROW_OWNER_PID struct {
	ucLocalAddr     [16]byte
	dwLocalScopeId  uint32
	dwLocalPort     BigEndianUint32
	ucRemoteAddr    [16]byte
	dwRemoteScopeId uint32
	dwRemotePort    BigEndianUint32
	dwState         MIB_TCP_STATE
	dwOwningPid     uint32
}

func (row MIB_TCPROW_OWNER_PID) state() MIB_TCP_STATE { return row.dwState }

func (row MIB_TCPROW_OWNER_PID) localPort() uint16 { return row.dwLocalPort.uint16() }

func (row MIB_TCP6ROW_OWNER_PID) state() MIB_TCP_STATE { return row.dwState }

func (row MIB_TCP6ROW_OWNER_PID) localPort() uint16 { return row.dwLocalPort.uint16() }

// MIB_UDPROW_OWNER_PID structure for IPv4.
// https://learn.microsoft.com/en-us/windows/win32/api/udpmib/ns-udpmib-mib_udprow_owner_pid
//
//nolint:unused
type MIB_UDPROW_OWNER_PID struct {
	dwLocalAddr BigEndianUint32
	dwLocalPort BigEndianUint32
	dwOwningPid uint32
}

// MIB_UDP6ROW_OWNER_PID structure for IPv6.
// https://learn.microsoft.com/en-us/windows/win32/api/udpmib/ns-udpmib-mib_udp6row_owner_pid
//
//nolint:unused
type MIB_UDP6ROW_OWNER_PID struct {
	ucLocalAddr    [16]byte
	dwLocalScopeId uint32
	dwLocalPort    BigEndianUint32
	dwOwningPid    uint32
}

// mibTable is the layout that MIB_TCPTABLE_OWNER_PID, MIB_TCP6TABLE_OWNER_PID,
// MIB_UDPTABLE_OWNER_PID and MIB_UDP6TABLE_OWNER_PID share.
// https://learn.microsoft.com/en-us/windows/win32/api/tcpmib/ns-tcpmib-mib_tcptable_owner_pid
type mibTable[T any] struct {
	dwNumEntries uint32
	// The first of dwNumEntries rows.
	table [1]T
}

// rows returns all rows of a table that was read into a buffer of bufferSize
// bytes, which must hold at least the struct. The result shares the memory of
// the buffer.
func (t *mibTable[T]) rows(bufferSize int) ([]T, error) {
	if err := win32.CheckBuffer(bufferSize, unsafe.Offsetof(t.table), unsafe.Sizeof(t.table[0]), t.dwNumEntries); err != nil {
		return nil, fmt.Errorf("table rows: %w", err)
	}

	return unsafe.Slice(&t.table[0], t.dwNumEntries), nil
}

type MIB_TCP_STATE uint32

const (
	_ MIB_TCP_STATE = iota
	TCPStateClosed
	TCPStateListening
	TCPStateSynSent
	TCPStateSynRcvd
	TCPStateEstablished
	TCPStateFinWait1
	TCPStateFinWait2
	TCPStateCloseWait
	TCPStateClosing
	TCPStateLastAck
	TCPStateTimeWait
	TCPStateDeleteTcb
)

func (state MIB_TCP_STATE) String() string {
	switch state {
	case TCPStateClosed:
		return "CLOSED"
	case TCPStateListening:
		return "LISTENING"
	case TCPStateSynSent:
		return "SYN_SENT"
	case TCPStateSynRcvd:
		return "SYN_RECEIVED"
	case TCPStateEstablished:
		return "ESTABLISHED"
	case TCPStateFinWait1:
		return "FIN_WAIT1"
	case TCPStateFinWait2:
		return "FIN_WAIT2"
	case TCPStateCloseWait:
		return "CLOSE_WAIT"
	case TCPStateClosing:
		return "CLOSING"
	case TCPStateLastAck:
		return "LAST_ACK"
	case TCPStateTimeWait:
		return "TIME_WAIT"
	case TCPStateDeleteTcb:
		return "DELETE_TCB"
	default:
		return fmt.Sprintf("UNKNOWN_%d", state)
	}
}

type BigEndianUint32 uint32

func (b BigEndianUint32) uint16() uint16 {
	data := make([]byte, 2)
	binary.BigEndian.PutUint16(data, uint16(b))

	return binary.LittleEndian.Uint16(data)
}

// Constants from Windows headers
const (
	IF_MAX_STRING_SIZE         = 256
	IF_MAX_PHYS_ADDRESS_LENGTH = 32
)

// MIB_IF_ROW2 represents network interface statistics
type MIB_IF_ROW2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               windows.GUID
	Alias                       [IF_MAX_STRING_SIZE + 1]uint16
	Description                 [IF_MAX_STRING_SIZE + 1]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [IF_MAX_PHYS_ADDRESS_LENGTH]byte
	PermanentPhysicalAddress    [IF_MAX_PHYS_ADDRESS_LENGTH]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 [16]byte
	ConnectionType              uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}
