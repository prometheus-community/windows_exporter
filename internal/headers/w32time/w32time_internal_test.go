// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package w32time

import (
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// statusSample is the W32TIME_STATUS_INFO that W32TimeQueryStatus returned
// on a Windows Server 2025 Hyper-V guest, up to the source string.
const statusSample = "" +
	"78000000 00000000 01000000 06000000" +
	"564d5450 00000000 f0b7a4eb a867dd01" +
	"e5060000 00000000 a2860100 00000000" +
	"e9ffffff 00000000 e8e5a530 70010000" +
	"c0fdffff ffffffff 02000000 03000000" +
	"59620200 40000000 00000000 00000000" +
	"f6ccb901 00000000 00000000 00000000" +
	"00000000 00000000"

func TestParseStatus(t *testing.T) {
	t.Parallel()

	raw, err := hex.DecodeString(strings.ReplaceAll(statusSample, " ", ""))
	require.NoError(t, err)
	require.Len(t, raw, int(unsafe.Sizeof(statusInfo{})))

	source, err := windows.UTF16PtrFromString("VM IC Time Synchronization Provider")
	require.NoError(t, err)

	// The sample points into the native buffer; point it at a Go string instead.
	binary.LittleEndian.PutUint64(raw[unsafe.Offsetof(statusInfo{}.wszSource):], uint64(uintptr(unsafe.Pointer(source))))

	info := new(statusInfo)
	copy(unsafe.Slice((*byte)(unsafe.Pointer(info)), len(raw)), raw)

	status, err := parseStatus(info)
	require.NoError(t, err)
	require.True(t, status.LastSuccessfulSync.Equal(time.Date(2026, 10, 29, 13, 25, 9, 659032000, time.UTC)), status.LastSuccessfulSync)

	status.LastSuccessfulSync = time.Time{}
	require.Equal(t, Status{
		LeapIndicator:  0,
		Stratum:        1,
		ReferenceID:    [4]byte{'V', 'M', 'T', 'P'},
		PollInterval:   64 * time.Second,
		RootDelay:      176500 * time.Nanosecond,
		RootDispersion: 10000200 * time.Nanosecond,
		Precision:      119 * time.Nanosecond, // 2^-23 s.
		Source:         "VM IC Time Synchronization Provider",
		PhaseOffset:    -57600 * time.Nanosecond,
		State:          StateSync,
		LastSyncResult: SyncResultSuccess,
	}, status)
}

func TestStatusLocalClock(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		stratum  uint32
		refID    [4]byte
		expected bool
	}{
		{name: "local clock", stratum: 1, refID: [4]byte{'L', 'O', 'C', 'L'}, expected: true},
		{name: "no time source", stratum: 0, expected: true},
		{name: "Hyper-V host", stratum: 1, refID: [4]byte{'V', 'M', 'T', 'P'}},
		{name: "time server", stratum: 2, refID: [4]byte{192, 0, 2, 1}},
		{name: "time server 76.79.67.76", stratum: 2, refID: [4]byte{'L', 'O', 'C', 'L'}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.expected, Status{Stratum: tc.stratum, ReferenceID: tc.refID}.LocalClock())
		})
	}
}

func TestParseStatusRejectsShortStructure(t *testing.T) {
	t.Parallel()

	_, err := parseStatus(&statusInfo{ulSize: 64})
	require.ErrorContains(t, err, "unexpected W32TIME_STATUS_INFO size 64")
}

// peerSamples are W32TIME_NTP_PEER_INFO entries that
// W32TimeQueryNTPProviderStatus returned on Windows 11 (build 26200): a peer
// in sync and a peer whose name does not resolve. The name pointers are zero.
//
//nolint:gochecknoglobals
var peerSamples = []string{
	"" +
		"38000000 00000000 744d12f3 01000000" +
		"0ee4eedb 3188dd01 00000000 00000000" +
		"07000000 5a000000 00000000 00000000" +
		"0303ff0a 0a000000",
	"" +
		"38000000 04000000 0a2287b1 10000000" +
		"00000000 00000000 f92a0780 70000000" +
		"00000000 5a000000 00000000 00000000" +
		"00000000 00000000",
}

func TestParseNTPPeers(t *testing.T) {
	t.Parallel()

	names := []string{"ntp1.example.net", "ntp2.example.net"}
	infos := make([]ntpPeerInfo, len(peerSamples))

	for i, sample := range peerSamples {
		raw, err := hex.DecodeString(strings.ReplaceAll(sample, " ", ""))
		require.NoError(t, err)
		require.Len(t, raw, int(unsafe.Sizeof(ntpPeerInfo{})))

		copy(unsafe.Slice((*byte)(unsafe.Pointer(&infos[i])), len(raw)), raw)

		infos[i].wszUniqueName, err = windows.UTF16PtrFromString(names[i])
		require.NoError(t, err)
	}

	peers, err := parseNTPPeers(&ntpProviderData{
		ulSize:    uint32(unsafe.Sizeof(ntpProviderData{})),
		cPeerInfo: uint32(len(infos)),
		pPeerInfo: &infos[0],
	})
	require.NoError(t, err)
	require.Len(t, peers, 2)

	require.True(t, peers[0].LastSuccessfulSync.Equal(time.Date(2026, 12, 9, 23, 6, 1, 562420600, time.UTC)), peers[0].LastSuccessfulSync)

	peers[0].LastSuccessfulSync = time.Time{}
	require.Equal(t, []Peer{
		{
			Name:             "ntp1.example.net",
			ValidSamples:     7,
			Mode:             3,
			Stratum:          3,
			Reachability:     255,
			HostPollInterval: 1024 * time.Second,
		},
		{
			Name:            "ntp2.example.net",
			ResolveAttempts: 4,
			LastSyncError:   0x80072af9, // WSAHOST_NOT_FOUND.
		},
	}, peers)
}

func TestParseNTPPeersWithoutPeers(t *testing.T) {
	t.Parallel()

	peers, err := parseNTPPeers(&ntpProviderData{ulSize: uint32(unsafe.Sizeof(ntpProviderData{}))})
	require.NoError(t, err)
	require.Empty(t, peers)
}

func TestParseNTPPeersProviderError(t *testing.T) {
	t.Parallel()

	_, err := parseNTPPeers(&ntpProviderData{
		ulSize:  uint32(unsafe.Sizeof(ntpProviderData{})),
		ulError: uint32(windows.ERROR_NOT_READY),
	})
	require.ErrorIs(t, err, windows.ERROR_NOT_READY)
}

func TestIsProviderNotFound(t *testing.T) {
	t.Parallel()

	// A disabled NtpClient provider returns HRESULT 0x80070490.
	require.True(t, isProviderNotFound(0x80070490))
	require.True(t, isProviderNotFound(uintptr(windows.ERROR_NOT_FOUND)))
	require.False(t, isProviderNotFound(0))
	require.False(t, isProviderNotFound(uintptr(windows.RPC_S_SERVER_UNAVAILABLE)))
	require.False(t, isProviderNotFound(uintptr(windows.ERROR_ACCESS_DENIED)))
}

func TestParseNTPPeersRejectsShortStructure(t *testing.T) {
	t.Parallel()

	info := ntpPeerInfo{ulSize: 48}

	_, err := parseNTPPeers(&ntpProviderData{
		ulSize:    uint32(unsafe.Sizeof(ntpProviderData{})),
		cPeerInfo: 1,
		pPeerInfo: &info,
	})
	require.ErrorContains(t, err, "unexpected W32TIME_NTP_PEER_INFO size 48")
}

func TestLog2Duration(t *testing.T) {
	t.Parallel()

	require.Equal(t, 1024*time.Second, log2Duration(10))
	require.Equal(t, time.Second, log2Duration(0))
	require.Equal(t, 500*time.Millisecond, log2Duration(-1))
	require.Zero(t, log2Duration(64))
}
