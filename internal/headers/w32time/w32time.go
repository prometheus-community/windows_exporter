// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package w32time reads the status of the local Windows Time service.
//
// w32time.dll exports the client side of the W32Time Remote Protocol
// ([MS-W32T]). The functions are not part of the Win32 API documentation; the
// structures follow [MS-W32T] 2.2.17, and their field meanings 3.2.1.1.
//
// [MS-W32T]: https://winprotocoldocs-bhdugrdyduf5h2e4.b02.azurefd.net/MS-W32T/%5bMS-W32T%5d.pdf
package w32time

import (
	"encoding/binary"
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/lazyproc"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"golang.org/x/sys/windows"
)

//nolint:gochecknoglobals
var (
	modw32time = windows.NewLazySystemDLL("w32time.dll")

	procW32TimeQueryStatus            = modw32time.NewProc("W32TimeQueryStatus")
	procW32TimeQueryNTPProviderStatus = modw32time.NewProc("W32TimeQueryNTPProviderStatus")
	procW32TimeQueryConfiguration     = modw32time.NewProc("W32TimeQueryConfiguration")
	procW32TimeBufferFree             = modw32time.NewProc("W32TimeBufferFree")

	// Each query has its own check, so that a missing export only disables
	// the sub-collector that calls it.
	load              = lazyproc.Once(modw32time, procW32TimeQueryStatus, procW32TimeBufferFree)
	loadNTPPeers      = lazyproc.Once(modw32time, procW32TimeQueryNTPProviderStatus, procW32TimeBufferFree)
	loadConfiguration = lazyproc.Once(modw32time, procW32TimeQueryConfiguration, procW32TimeBufferFree)
)

// Load checks that w32time.dll exports the functions QueryStatus calls.
// Call it in Build: a missing export panics on the first call otherwise.
func Load() error { return load() }

// LoadNTPPeers checks that w32time.dll exports the functions QueryNTPPeers
// calls.
func LoadNTPPeers() error { return loadNTPPeers() }

// LoadConfiguration checks that w32time.dll exports the functions
// QueryConfiguration calls.
func LoadConfiguration() error { return loadConfiguration() }

// statusInfo is W32TIME_STATUS_INFO ([MS-W32T] 2.2.17). The layout matches
// the C structure on amd64 and arm64 only: on 386, Go aligns the 64-bit
// fields to 4 bytes instead of 8, so parseStatus rejects that layout.
type statusInfo struct {
	ulSize                uint32
	eLeapIndicator        uint32
	nStratum              uint32
	nPollInterval         int32
	refidSource           uint32
	qwLastSyncTicks       uint64 // FILETIME of the last successful synchronization.
	toRootDelay           int64  // 100 ns units.
	tpRootDispersion      uint64 // 100 ns units.
	nClockPrecision       int32
	wszSource             *uint16
	toSysPhaseOffset      int64 // 100 ns units.
	ulLcState             uint32
	ulTSFlags             uint32
	ulClockRate           uint32
	ulNetlogonServiceBits uint32
	eLastSyncResult       uint32
	tpTimeLastGoodSync    uint64 // Time since the last good synchronization, 100 ns units.
	cEntries              uint32
	pEntries              uintptr
}

// State is the state of the clock discipline algorithm ([MS-W32T] 2.2.7).
type State uint32

const (
	StateUnset State = iota
	StateHold
	StateSync
	StateSpike
)

// SyncResult is a TimeSync_ReturnResult code ([MS-W32T] 3.2.5.1).
type SyncResult uint32

const (
	SyncResultSuccess SyncResult = iota
	SyncResultNoData
	SyncResultStaleData
	SyncResultChangeTooBig
	SyncResultShutdown
)

// Status is the status of the local Windows Time service, as reported by
// w32tm /query /status.
type Status struct {
	LeapIndicator uint32
	Stratum       uint32
	// ReferenceID identifies the time source in network byte order: four ASCII
	// characters for stratum 1, a value derived from the address of the time
	// server above.
	ReferenceID [4]byte
	// PollInterval is the time between two synchronizations.
	PollInterval   time.Duration
	RootDelay      time.Duration
	RootDispersion time.Duration
	Precision      time.Duration
	Source         string
	PhaseOffset    time.Duration
	State          State
	LastSyncResult SyncResult
	// LastSuccessfulSync is zero when the service has not synchronized yet.
	LastSuccessfulSync time.Time
}

// referenceIDLocal is the reference ID of the local CMOS clock.
//
//nolint:gochecknoglobals
var referenceIDLocal = [4]byte{'L', 'O', 'C', 'L'}

// LocalClock reports whether the service runs on the clock of the host instead
// of a time source. Source tells the same, but Windows localizes that text.
func (s Status) LocalClock() bool {
	switch s.Stratum {
	case 0: // Unspecified: the service has no time source.
		return true
	case 1: // Above stratum 1, the same bytes can be an IPv4 address.
		return s.ReferenceID == referenceIDLocal
	default:
		return false
	}
}

// QueryStatus returns the status of the local Windows Time service. It needs
// no administrative rights. It fails when the service is not running.
func QueryStatus() (Status, error) {
	var info *statusInfo

	r0, _, _ := syscall.SyscallN(procW32TimeQueryStatus.Addr(), 0, uintptr(unsafe.Pointer(&info)))
	if r0 != 0 {
		return Status{}, fmt.Errorf("W32TimeQueryStatus: %w", windows.Errno(r0))
	}

	if info == nil {
		return Status{}, fmt.Errorf("W32TimeQueryStatus: %w", windows.ERROR_INVALID_DATA)
	}

	// The strings are part of the same buffer, so it is freed once.
	defer syscall.SyscallN(procW32TimeBufferFree.Addr(), uintptr(unsafe.Pointer(info))) //nolint:errcheck

	return parseStatus(info)
}

func parseStatus(info *statusInfo) (Status, error) {
	// The size is the same on 386, but the fields are shifted.
	if unsafe.Offsetof(info.qwLastSyncTicks) != 24 {
		return Status{}, fmt.Errorf("W32TimeQueryStatus: %w: W32TIME_STATUS_INFO layout of this architecture", errors.ErrUnsupported)
	}

	if uintptr(info.ulSize) < unsafe.Sizeof(*info) {
		return Status{}, fmt.Errorf("W32TimeQueryStatus: unexpected W32TIME_STATUS_INFO size %d, want %d", info.ulSize, unsafe.Sizeof(*info))
	}

	status := Status{
		LeapIndicator:  info.eLeapIndicator,
		Stratum:        info.nStratum,
		PollInterval:   log2Duration(info.nPollInterval),
		RootDelay:      time.Duration(info.toRootDelay) * 100,
		RootDispersion: time.Duration(info.tpRootDispersion) * 100,
		Precision:      log2Duration(info.nClockPrecision),
		PhaseOffset:    time.Duration(info.toSysPhaseOffset) * 100,
		State:          State(info.ulLcState),
		LastSyncResult: SyncResult(info.eLastSyncResult),
	}

	// The field holds the bytes in network order.
	binary.NativeEndian.PutUint32(status.ReferenceID[:], info.refidSource)

	if info.wszSource != nil {
		status.Source = win32.UTF16PtrToString(info.wszSource)
	}

	if info.qwLastSyncTicks != 0 {
		lastSync := windows.Filetime{
			LowDateTime:  uint32(info.qwLastSyncTicks),
			HighDateTime: uint32(info.qwLastSyncTicks >> 32),
		}
		status.LastSuccessfulSync = time.Unix(0, lastSync.Nanoseconds())
	}

	return status, nil
}

// ntpProviderData is W32TIME_NTP_PROVIDER_DATA ([MS-W32T] 2.2.4).
type ntpProviderData struct {
	ulSize       uint32
	ulError      uint32
	ulErrorMsgID uint32
	cPeerInfo    uint32
	pPeerInfo    *ntpPeerInfo
}

// ntpPeerInfo is W32TIME_NTP_PEER_INFO ([MS-W32T] 2.2.5). Like statusInfo,
// the layout matches the C structure on amd64 and arm64 only.
type ntpPeerInfo struct {
	ulSize                uint32
	ulResolveAttempts     uint32
	u64TimeRemaining      uint64 // 100 ns units.
	u64LastSuccessfulSync uint64 // FILETIME, 0 if the peer never synchronized.
	ulLastSyncError       uint32
	ulLastSyncErrorMsgID  uint32
	ulValidDataCounter    uint32
	ulAuthTypeMsgID       uint32
	wszUniqueName         *uint16
	ulMode                uint8
	ulStratum             uint8
	ulReachability        uint8
	ulPeerPollInterval    uint8
	ulHostPollInterval    uint8
}

// Peer is the state of one time peer of the NtpClient time provider, as
// reported by w32tm /query /peers /verbose.
type Peer struct {
	// Name is the peer as W32Time names it, for example the host of an
	// NtpServer entry or a domain controller.
	Name string
	// ResolveAttempts counts the consecutive failed attempts to resolve the
	// peer; 0 when the last one succeeded. Windows wraps it around to 0.
	ResolveAttempts uint32
	// LastSyncError is the Windows error code of the last synchronization
	// with the peer; 0 on success.
	LastSyncError uint32
	// ValidSamples is the number of valid time samples from the peer that
	// W32Time holds.
	ValidSamples uint32
	Mode         uint8
	Stratum      uint8
	// Reachability is the 8-bit NTP reachability register: one bit per poll,
	// 255 when the last 8 polls got an answer.
	Reachability uint8
	// HostPollInterval is how often W32Time polls the peer; 0 when unspecified.
	HostPollInterval time.Duration
	// LastSuccessfulSync is zero when the peer has not synchronized yet.
	LastSuccessfulSync time.Time
}

// QueryNTPPeers returns the time peers of the NtpClient time provider of the
// local Windows Time service. It needs no administrative rights. It fails when
// the service is not running. It returns no peers when the NtpClient provider
// is disabled.
func QueryNTPPeers() ([]Peer, error) {
	var data *ntpProviderData

	provider, err := windows.UTF16PtrFromString("NtpClient")
	if err != nil {
		return nil, err
	}

	r0, _, _ := syscall.SyscallN(procW32TimeQueryNTPProviderStatus.Addr(),
		0, // Local computer.
		0, // Reserved flags.
		uintptr(unsafe.Pointer(provider)),
		uintptr(unsafe.Pointer(&data)),
	)
	if isProviderNotFound(r0) {
		return nil, nil
	}

	if r0 != 0 {
		return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: %w", windows.Errno(r0))
	}

	if data == nil {
		return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: %w", windows.ERROR_INVALID_DATA)
	}

	// The peers and their names are part of the same buffer, so it is freed once.
	defer syscall.SyscallN(procW32TimeBufferFree.Addr(), uintptr(unsafe.Pointer(data))) //nolint:errcheck

	return parseNTPPeers(data)
}

// hresultNotFound is HRESULT_FROM_WIN32(ERROR_NOT_FOUND).
const hresultNotFound = 0x80070490

// isProviderNotFound reports whether a W32TimeQueryNTPProviderStatus status
// means that the NtpClient provider is disabled, for example on Hyper-V guests
// that only use VMICTimeProvider. Such a host has no NTP peers.
func isProviderNotFound(status uintptr) bool {
	code := uint32(status)

	return code == hresultNotFound || code == uint32(windows.ERROR_NOT_FOUND)
}

func parseNTPPeers(data *ntpProviderData) ([]Peer, error) {
	if unsafe.Offsetof(ntpPeerInfo{}.wszUniqueName) != 40 || unsafe.Offsetof(data.pPeerInfo) != 16 {
		return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: %w: W32TIME_NTP_PEER_INFO layout of this architecture", errors.ErrUnsupported)
	}

	if uintptr(data.ulSize) < unsafe.Sizeof(*data) {
		return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: unexpected W32TIME_NTP_PROVIDER_DATA size %d, want %d", data.ulSize, unsafe.Sizeof(*data))
	}

	// A nonzero ulError means that the NtpClient provider itself fails
	// ([MS-W32T] 2.2.4), whether or not it reports peers.
	if data.ulError != 0 {
		return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: NtpClient provider error: %w", windows.Errno(data.ulError))
	}

	if data.cPeerInfo == 0 || data.pPeerInfo == nil {
		return []Peer{}, nil
	}

	// The RPC client stub in w32time.dll unmarshals the array with the IDL
	// structure, so the stride is its size, not ulSize.
	infos := unsafe.Slice(data.pPeerInfo, data.cPeerInfo)
	peers := make([]Peer, 0, len(infos))

	for i := range infos {
		info := &infos[i]

		if uintptr(info.ulSize) < unsafe.Sizeof(*info) {
			return nil, fmt.Errorf("W32TimeQueryNTPProviderStatus: unexpected W32TIME_NTP_PEER_INFO size %d, want %d", info.ulSize, unsafe.Sizeof(*info))
		}

		peer := Peer{
			ResolveAttempts: info.ulResolveAttempts,
			LastSyncError:   info.ulLastSyncError,
			ValidSamples:    info.ulValidDataCounter,
			Mode:            info.ulMode,
			Stratum:         info.ulStratum,
			Reachability:    info.ulReachability,
		}

		if info.wszUniqueName != nil {
			peer.Name = win32.UTF16PtrToString(info.wszUniqueName)
		}

		if info.ulHostPollInterval != 0 {
			peer.HostPollInterval = log2Duration(int32(info.ulHostPollInterval))
		}

		if info.u64LastSuccessfulSync != 0 {
			lastSync := windows.Filetime{
				LowDateTime:  uint32(info.u64LastSuccessfulSync),
				HighDateTime: uint32(info.u64LastSuccessfulSync >> 32),
			}
			peer.LastSuccessfulSync = time.Unix(0, lastSync.Nanoseconds())
		}

		peers = append(peers, peer)
	}

	return peers, nil
}

// log2Duration converts an NTP interval, a power of two in seconds, such as
// the poll interval or the clock precision.
func log2Duration(exponent int32) time.Duration {
	if exponent < -63 || exponent > 32 {
		return 0
	}

	if exponent >= 0 {
		return time.Duration(1<<exponent) * time.Second
	}

	return time.Duration(float64(time.Second) / float64(uint64(1)<<-exponent))
}
