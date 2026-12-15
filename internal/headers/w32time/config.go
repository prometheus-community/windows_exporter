// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package w32time

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// configurationBasic is W32TIME_CONFIGURATION_BASIC ([MS-W32T] 2.2.14).
type configurationBasic struct {
	ulSize                      uint32
	ulEventLogFlags             uint32
	ulAnnounceFlags             uint32
	ulTimeJumpAuditOffset       uint32
	ulMinPollInterval           uint32 // Exponent of 2, in seconds.
	ulMaxPollInterval           uint32 // Exponent of 2, in seconds.
	ulMaxNegPhaseCorrection     uint32 // Seconds.
	ulMaxPosPhaseCorrection     uint32 // Seconds.
	ulMaxAllowedPhaseOffset     uint32 // Seconds.
	ulEventLogFlagsFlag         uint32
	ulAnnounceFlagsFlag         uint32
	ulTimeJumpAuditOffsetFlag   uint32
	ulMinPollIntervalFlag       uint32
	ulMaxPollIntervalFlag       uint32
	ulMaxNegPhaseCorrectionFlag uint32
	ulMaxPosPhaseCorrectionFlag uint32
	ulMaxAllowedPhaseOffsetFlag uint32
}

// configurationAdvanced is W32TIME_CONFIGURATION_ADVANCED ([MS-W32T] 2.2.15).
type configurationAdvanced struct {
	ulSize                     uint32
	ulFrequencyCorrectRate     uint32
	ulPollAdjustFactor         uint32
	ulLargePhaseOffset         uint32 // 100 ns units.
	ulSpikeWatchPeriod         uint32 // Seconds.
	ulLocalClockDispersion     uint32
	ulHoldPeriod               uint32
	ulPhaseCorrectRate         uint32
	ulUpdateInterval           uint32
	ulFrequencyCorrectRateFlag uint32
	ulPollAdjustFactorFlag     uint32
	ulLargePhaseOffsetFlag     uint32
	ulSpikeWatchPeriodFlag     uint32
	ulLocalClockDispersionFlag uint32
	ulHoldPeriodFlag           uint32
	ulPhaseCorrectRateFlag     uint32
	ulUpdateIntervalFlag       uint32
}

// configurationDefault is W32TIME_CONFIGURATION_DEFAULT ([MS-W32T] 2.2.16).
type configurationDefault struct {
	ulSize               uint32
	wszFileLogName       *uint16
	wszFileLogEntries    *uint16
	ulFileLogSize        uint32
	ulFileLogFlags       uint32
	ulFileLogNameFlag    uint32
	ulFileLogEntriesFlag uint32
	ulFileLogSizeFlag    uint32
	ulFileLogFlagsFlag   uint32
}

// configurationInfo is W32TIME_CONFIGURATION_INFO ([MS-W32T] 2.2.13). Like
// statusInfo, the layout matches the C structure on amd64 and arm64 only.
type configurationInfo struct {
	ulSize          uint32
	basicConfig     configurationBasic
	advancedConfig  configurationAdvanced
	defaultConfig   configurationDefault
	cProviderConfig uint32
	pProviderConfig *unsafe.Pointer // Array of cProviderConfig *configurationProvider.
	cEntries        uint32
	pEntries        uintptr
}

// configurationProvider is W32TIME_CONFIGURATION_PROVIDER ([MS-W32T] 2.2.8).
type configurationProvider struct {
	ulSize              uint32
	ulInputProvider     uint32
	ulEnabled           uint32
	wszDllName          *uint16
	wszProviderName     *uint16
	ulDllNameFlag       uint32
	ulProviderNameFlag  uint32
	ulInputProviderFlag uint32
	ulEnabledFlag       uint32
	pProviderConfig     *providerConfig
}

// providerConfig is W32TIME_PROVIDER_CONFIG ([MS-W32T] 2.2.9). The
// W32TIME_PROVIDER_CONFIG_DATA union it points to holds a single pointer.
type providerConfig struct {
	ulSize              uint32
	ulProviderType      uint32
	pProviderConfigData *unsafe.Pointer // Points to the *ntpClientProviderConfigData.
}

// providerTypeNtpClient selects W32TIME_NTPCLIENT_PROVIDER_CONFIG_DATA in
// W32TIME_PROVIDER_CONFIG_DATA.
const providerTypeNtpClient = 0

// ntpClientProviderConfigData is W32TIME_NTPCLIENT_PROVIDER_CONFIG_DATA
// ([MS-W32T] 2.2.11).
type ntpClientProviderConfigData struct {
	ulSize                                 uint32
	ulAllowNonstandardModeCombinations     uint32
	ulCrossSiteSyncFlags                   uint32
	ulResolvePeerBackoffMinutes            uint32
	ulResolvePeerBackoffMaxTimes           uint32
	ulCompatibilityFlags                   uint32
	ulEventLogFlags                        uint32
	ulLargeSampleSkew                      uint32
	ulSpecialPollInterval                  uint32 // Seconds.
	wszType                                *uint16
	wszNtpServer                           *uint16
	ulAllowNonstandardModeCombinationsFlag uint32
	ulCrossSiteSyncFlagsFlag               uint32
	ulResolvePeerBackoffMinutesFlag        uint32
	ulResolvePeerBackoffMaxTimesFlag       uint32
	ulCompatibilityFlagsFlag               uint32
	ulEventLogFlagsFlag                    uint32
	ulLargeSampleSkewFlag                  uint32
	ulSpecialPollIntervalFlag              uint32
	ulTypeFlag                             uint32
	ulNtpServerFlag                        uint32
	cEntries                               uint32
	pEntries                               uintptr
}

// maxProviders bounds the provider list that parseConfiguration walks.
const maxProviders = 64

// Configuration is the configuration that the local Windows Time service
// uses, as reported by w32tm /query /configuration. Group Policy settings are
// already applied.
type Configuration struct {
	// AnnounceFlags is the AnnounceFlags bitmask.
	AnnounceFlags uint32
	// MinPollInterval and MaxPollInterval bound the poll interval.
	MinPollInterval time.Duration
	MaxPollInterval time.Duration
	// MaxNegPhaseCorrection and MaxPosPhaseCorrection are in seconds;
	// 0xFFFFFFFF means unlimited.
	MaxNegPhaseCorrection uint32
	MaxPosPhaseCorrection uint32
	// MaxAllowedPhaseOffset is in seconds.
	MaxAllowedPhaseOffset uint32
	// LargePhaseOffset is the threshold above which a time offset is a spike.
	LargePhaseOffset time.Duration
	// SpikeWatchPeriod is in seconds.
	SpikeWatchPeriod uint32
	// SpecialPollInterval is in seconds. HasNTPClient is false when the
	// service reported no NtpClient provider, and SpecialPollInterval is then 0.
	SpecialPollInterval uint32
	HasNTPClient        bool
}

// QueryConfiguration returns the configuration of the local Windows Time
// service. It needs administrative rights: it fails with
// ERROR_ACCESS_DENIED otherwise, and when the service is not running.
func QueryConfiguration() (Configuration, error) {
	var info *configurationInfo

	r0, _, _ := syscall.SyscallN(procW32TimeQueryConfiguration.Addr(), 0, uintptr(unsafe.Pointer(&info)))
	if r0 != 0 {
		return Configuration{}, fmt.Errorf("W32TimeQueryConfiguration: %w", windows.Errno(r0))
	}

	if info == nil {
		return Configuration{}, fmt.Errorf("W32TimeQueryConfiguration: %w", windows.ERROR_INVALID_DATA)
	}

	// The provider configuration is part of the same buffer, so it is freed once.
	defer syscall.SyscallN(procW32TimeBufferFree.Addr(), uintptr(unsafe.Pointer(info))) //nolint:errcheck

	return parseConfiguration(info)
}

func parseConfiguration(info *configurationInfo) (Configuration, error) {
	if unsafe.Sizeof(*info) != 224 || unsafe.Sizeof(configurationProvider{}) != 56 ||
		unsafe.Sizeof(ntpClientProviderConfigData{}) != 112 {
		return Configuration{}, fmt.Errorf("W32TimeQueryConfiguration: %w: W32TIME_CONFIGURATION_INFO layout of this architecture", errors.ErrUnsupported)
	}

	for _, s := range []struct {
		name      string
		got, want uintptr
	}{
		{"W32TIME_CONFIGURATION_INFO", uintptr(info.ulSize), unsafe.Sizeof(*info)},
		{"W32TIME_CONFIGURATION_BASIC", uintptr(info.basicConfig.ulSize), unsafe.Sizeof(info.basicConfig)},
		{"W32TIME_CONFIGURATION_ADVANCED", uintptr(info.advancedConfig.ulSize), unsafe.Sizeof(info.advancedConfig)},
	} {
		if s.got < s.want {
			return Configuration{}, fmt.Errorf("W32TimeQueryConfiguration: unexpected %s size %d, want %d", s.name, s.got, s.want)
		}
	}

	basic := &info.basicConfig
	advanced := &info.advancedConfig

	config := Configuration{
		AnnounceFlags:         basic.ulAnnounceFlags,
		MinPollInterval:       log2Duration(int32(basic.ulMinPollInterval)),
		MaxPollInterval:       log2Duration(int32(basic.ulMaxPollInterval)),
		MaxNegPhaseCorrection: basic.ulMaxNegPhaseCorrection,
		MaxPosPhaseCorrection: basic.ulMaxPosPhaseCorrection,
		MaxAllowedPhaseOffset: basic.ulMaxAllowedPhaseOffset,
		LargePhaseOffset:      time.Duration(advanced.ulLargePhaseOffset) * 100,
		SpikeWatchPeriod:      advanced.ulSpikeWatchPeriod,
	}

	ntpClient, err := findNTPClient(info)
	if err != nil {
		return Configuration{}, err
	}

	if ntpClient != nil {
		config.HasNTPClient = true
		config.SpecialPollInterval = ntpClient.ulSpecialPollInterval
	}

	return config, nil
}

// findNTPClient returns the configuration of the NtpClient provider, or nil
// when the service reported none.
func findNTPClient(info *configurationInfo) (*ntpClientProviderConfigData, error) {
	if info.cProviderConfig == 0 || info.pProviderConfig == nil {
		return nil, nil //nolint:nilnil
	}

	if info.cProviderConfig > maxProviders {
		return nil, fmt.Errorf("W32TimeQueryConfiguration: unexpected provider count %d", info.cProviderConfig)
	}

	for _, p := range unsafe.Slice(info.pProviderConfig, info.cProviderConfig) {
		provider := (*configurationProvider)(p)
		if provider == nil {
			continue
		}

		if uintptr(provider.ulSize) < unsafe.Sizeof(*provider) {
			return nil, fmt.Errorf("W32TimeQueryConfiguration: unexpected W32TIME_CONFIGURATION_PROVIDER size %d, want %d", provider.ulSize, unsafe.Sizeof(*provider))
		}

		if provider.wszProviderName == nil ||
			!strings.EqualFold(windows.UTF16PtrToString(provider.wszProviderName), "NtpClient") {
			continue
		}

		config := provider.pProviderConfig
		if config != nil && uintptr(config.ulSize) < unsafe.Sizeof(*config) {
			return nil, fmt.Errorf("W32TimeQueryConfiguration: unexpected W32TIME_PROVIDER_CONFIG size %d, want %d", config.ulSize, unsafe.Sizeof(*config))
		}

		if config == nil || config.ulProviderType != providerTypeNtpClient ||
			config.pProviderConfigData == nil || *config.pProviderConfigData == nil {
			return nil, nil //nolint:nilnil
		}

		data := (*ntpClientProviderConfigData)(*config.pProviderConfigData)
		if uintptr(data.ulSize) < unsafe.Sizeof(*data) {
			return nil, fmt.Errorf("W32TimeQueryConfiguration: unexpected W32TIME_NTPCLIENT_PROVIDER_CONFIG_DATA size %d, want %d", data.ulSize, unsafe.Sizeof(*data))
		}

		return data, nil
	}

	return nil, nil //nolint:nilnil
}
