// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package w32time

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The samples are what W32TimeQueryConfiguration returned on a Windows Server
// 2025 (build 26100) NTP client, with the pointers set to zero. w32tm /query
// /configuration showed the same values.
const (
	configurationInfoSample = "" +
		"e0000000 44000000 02000000 0a000000" +
		"80700000 06000000 09000000 100e0000" +
		"100e0000 2c010000 02000000 02000000" +
		"02000000 02000000 02000000 02000000" +
		"02000000 02000000 44000000 04000000" +
		"05000000 80f0fa02 84030000 0a000000" +
		"05000000 01000000 64000000 02000000" +
		"02000000 02000000 02000000 02000000" +
		"02000000 02000000 02000000 00000000" +
		"30000000 00000000 00000000 00000000" +
		"00000000 00000000 00000000 00000000" +
		"02000000 02000000 02000000 00000000" +
		"04000000 00000000 00000000 00000000" +
		"00000000 00000000 00000000 00000000"

	configurationProviderSample = "" +
		"38000000 01000000 01000000 00000000" +
		"00000000 00000000 00000000 00000000" +
		"02000000 02000000 02000000 02000000" +
		"00000000 00000000"

	providerConfigSample = "8c010000 00000000 00000000 00000000"

	ntpClientConfigSample = "" +
		"70000000 01000000 00000000 0f000000" +
		"07000000 00000080 01000000 03000000" +
		"00020000 00000000 00000000 00000000" +
		"00000000 00000000 02000000 00000000" +
		"02000000 02000000 02000000 02000000" +
		"02000000 02000000 02000000 02000000" +
		"00000000 00000000 00000000 00000000"
)

// fillFromHex copies a hex sample into the native structure that dst points to.
func fillFromHex[T any](t *testing.T, sample string, dst *T) {
	t.Helper()

	raw, err := hex.DecodeString(strings.ReplaceAll(sample, " ", ""))
	require.NoError(t, err)
	require.Len(t, raw, int(unsafe.Sizeof(*dst)))

	copy(unsafe.Slice((*byte)(unsafe.Pointer(dst)), len(raw)), raw)
}

func utf16Ptr(t *testing.T, s string) *uint16 {
	t.Helper()

	p, err := windows.UTF16PtrFromString(s)
	require.NoError(t, err)

	return p
}

// sampleConfiguration rebuilds the sample buffer with Go pointers. The
// NtpServer provider has no provider configuration, as on Windows.
func sampleConfiguration(t *testing.T) *configurationInfo {
	t.Helper()

	ntpClientData := new(ntpClientProviderConfigData)
	fillFromHex(t, ntpClientConfigSample, ntpClientData)

	union := unsafe.Pointer(ntpClientData)

	config := new(providerConfig)
	fillFromHex(t, providerConfigSample, config)
	config.pProviderConfigData = &union

	ntpClient := new(configurationProvider)
	fillFromHex(t, configurationProviderSample, ntpClient)
	ntpClient.wszProviderName = utf16Ptr(t, "NtpClient")
	ntpClient.pProviderConfig = config

	ntpServer := &configurationProvider{ulSize: uint32(unsafe.Sizeof(configurationProvider{}))}
	ntpServer.wszProviderName = utf16Ptr(t, "NtpServer")

	providers := []unsafe.Pointer{unsafe.Pointer(ntpServer), unsafe.Pointer(ntpClient)}

	info := new(configurationInfo)
	fillFromHex(t, configurationInfoSample, info)
	info.cProviderConfig = uint32(len(providers))
	info.pProviderConfig = &providers[0]

	return info
}

func TestParseConfiguration(t *testing.T) {
	t.Parallel()

	config, err := parseConfiguration(sampleConfiguration(t))
	require.NoError(t, err)
	require.Equal(t, Configuration{
		AnnounceFlags:         10,
		MinPollInterval:       64 * time.Second,
		MaxPollInterval:       512 * time.Second,
		MaxNegPhaseCorrection: 3600,
		MaxPosPhaseCorrection: 3600,
		MaxAllowedPhaseOffset: 300,
		LargePhaseOffset:      5 * time.Second,
		SpikeWatchPeriod:      900,
		SpecialPollInterval:   512,
		HasNTPClient:          true,
	}, config)
}

func TestParseConfigurationWithoutNTPClient(t *testing.T) {
	t.Parallel()

	info := sampleConfiguration(t)
	info.cProviderConfig = 1 // Only the NtpServer provider.

	config, err := parseConfiguration(info)
	require.NoError(t, err)
	require.False(t, config.HasNTPClient)
	require.Zero(t, config.SpecialPollInterval)
	require.Equal(t, 5*time.Second, config.LargePhaseOffset)
}

func TestParseConfigurationUnlimitedCorrection(t *testing.T) {
	t.Parallel()

	info := sampleConfiguration(t)
	info.basicConfig.ulMaxPosPhaseCorrection = 0xFFFFFFFF

	config, err := parseConfiguration(info)
	require.NoError(t, err)
	require.Equal(t, uint32(0xFFFFFFFF), config.MaxPosPhaseCorrection)
}

func TestParseConfigurationRejectsShortProvider(t *testing.T) {
	t.Parallel()

	info := sampleConfiguration(t)
	(*configurationProvider)(*info.pProviderConfig).ulSize = 16

	_, err := parseConfiguration(info)
	require.ErrorContains(t, err, "unexpected W32TIME_CONFIGURATION_PROVIDER size 16")
}

func TestParseConfigurationRejectsShortStructure(t *testing.T) {
	t.Parallel()

	info := sampleConfiguration(t)
	info.advancedConfig.ulSize = 32

	_, err := parseConfiguration(info)
	require.ErrorContains(t, err, "unexpected W32TIME_CONFIGURATION_ADVANCED size 32")
}
