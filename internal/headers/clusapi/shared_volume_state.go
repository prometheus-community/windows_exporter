// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

package clusapi

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// CLUSTER_SHARED_VOLUME_STATE values.
// https://learn.microsoft.com/en-us/windows/win32/api/clusapi/ne-clusapi-cluster_shared_volume_state
const (
	SharedVolumeStateUnavailable           = 0
	SharedVolumeStatePaused                = 1
	SharedVolumeStateActive                = 2
	SharedVolumeStateActiveRedirected      = 3
	SharedVolumeStateActiveBlockRedirected = 4
)

// Byte layout of CLUSTER_SHARED_VOLUME_STATE_INFO(_EX). The three names are
// WCHAR[MAX_PATH] arrays. [MS-CMRP] 2.2.3.32 lists the _EX fields without
// padding (1580 bytes); clusapi.h aligns the two ULONGLONG reasons to 8 bytes
// (1584 bytes). The structure without reasons is 1044 bytes.
// https://learn.microsoft.com/en-us/windows/win32/api/clusapi/ns-clusapi-cluster_shared_volume_state_info_ex
// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cmrp/326dce1b-b173-47f7-bfd3-f94464a30d07
const (
	sharedVolumeNameSize         = 260 * 2
	sharedVolumeNodeOffset       = sharedVolumeNameSize
	sharedVolumeStateOffset      = sharedVolumeNodeOffset + sharedVolumeNameSize
	sharedVolumeFriendlyOffset   = sharedVolumeStateOffset + 4
	sharedVolumeReasonsOffset    = sharedVolumeFriendlyOffset + sharedVolumeNameSize
	sharedVolumeStateInfoSize    = sharedVolumeFriendlyOffset
	sharedVolumeStateInfoExSize  = sharedVolumeReasonsOffset + 16
	sharedVolumeStateInfoExAlign = (sharedVolumeReasonsOffset+7)&^7 + 16
)

// SharedVolumeState is one CLUSTER_SHARED_VOLUME_STATE_INFO(_EX) entry: the
// state of a Cluster Shared Volume as seen by one node.
type SharedVolumeState struct {
	Resource string
	// VolumeName is usually the volume GUID path (\\?\Volume{...}\).
	VolumeName   string
	NodeName     string
	FriendlyName string
	State        uint32
	// HasReasons is false for the structure without redirect reasons.
	HasReasons bool
	// RedirectedIOReason explains file system redirected access.
	RedirectedIOReason uint64
	// BlockRedirectedIOReason explains block redirected access. clusapi.h
	// calls it VolumeRedirectedIOReason.
	BlockRedirectedIOReason uint64
}

// VolumeGUID returns the GUID of a \\?\Volume{...}\ volume name in the
// format of MSCluster_DiskPartition.VolumeGuid: lower case, without braces.
func (s SharedVolumeState) VolumeGUID() (string, bool) {
	start := strings.IndexByte(s.VolumeName, '{')
	end := strings.IndexByte(s.VolumeName, '}')

	if start < 0 || end-start != 37 {
		return "", false
	}

	guid := strings.ToLower(s.VolumeName[start+1 : end])
	for index, char := range guid {
		switch index {
		case 8, 13, 18, 23:
			if char != '-' {
				return "", false
			}
		default:
			if !strings.ContainsRune("0123456789abcdef", char) {
				return "", false
			}
		}
	}

	return guid, true
}

// ParseSharedVolumeStates decodes the output of
// CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES. The documentation does
// not name the output format. Windows Server 2025 returns a value list of
// CLUSPROP_SYNTAX_LIST_VALUE_BINARY entries, one aligned (clusapi.h)
// CLUSTER_SHARED_VOLUME_STATE_INFO_EX per node, as [MS-CMRP] also uses for the
// same states in notifications. That is tried first. Plain arrays and the
// packed and pre-2012 R2 structures are accepted as a fallback for releases
// that were not tested; the entry size tells the structure.
func ParseSharedVolumeStates(data []byte) ([]SharedVolumeState, error) {
	if len(data) == 0 {
		return nil, nil
	}

	if values, err := ParseValueList(data); err == nil {
		states := make([]SharedVolumeState, 0, len(values))

		for _, value := range values {
			state, err := parseSharedVolumeState(value.Data)
			if err != nil {
				return nil, fmt.Errorf("value syntax %#x: %w (%s)", value.Syntax, err, describeBuffer(data))
			}

			states = append(states, state)
		}

		return states, nil
	}

	for _, size := range []int{sharedVolumeStateInfoExAlign, sharedVolumeStateInfoExSize, sharedVolumeStateInfoSize} {
		if len(data)%size != 0 {
			continue
		}

		states := make([]SharedVolumeState, 0, len(data)/size)

		for entry := range len(data) / size {
			state, err := parseSharedVolumeState(data[entry*size : (entry+1)*size])
			if err != nil {
				return nil, fmt.Errorf("entry %d: %w (%s)", entry, err, describeBuffer(data))
			}

			states = append(states, state)
		}

		return states, nil
	}

	return nil, fmt.Errorf("unknown shared volume state format (%s)", describeBuffer(data))
}

func parseSharedVolumeState(data []byte) (SharedVolumeState, error) {
	reasonsOffset := 0

	switch len(data) {
	case sharedVolumeStateInfoSize:
	case sharedVolumeStateInfoExSize:
		reasonsOffset = sharedVolumeReasonsOffset
	case sharedVolumeStateInfoExAlign:
		reasonsOffset = sharedVolumeStateInfoExAlign - 16
	default:
		return SharedVolumeState{}, fmt.Errorf("shared volume state has %d bytes, want %d, %d or %d",
			len(data), sharedVolumeStateInfoSize, sharedVolumeStateInfoExSize, sharedVolumeStateInfoExAlign)
	}

	if len(data) < sharedVolumeStateInfoSize {
		return SharedVolumeState{}, fmt.Errorf("shared volume state has %d bytes", len(data))
	}

	state := SharedVolumeState{
		VolumeName: sharedVolumeName(data, 0),
		NodeName:   sharedVolumeName(data, sharedVolumeNodeOffset),
		State:      binary.LittleEndian.Uint32(data[sharedVolumeStateOffset:sharedVolumeFriendlyOffset]),
	}

	if reasonsOffset == 0 {
		return state, nil
	}

	if len(data) < reasonsOffset+16 {
		return SharedVolumeState{}, fmt.Errorf("shared volume state has %d bytes", len(data))
	}

	state.HasReasons = true
	state.FriendlyName = sharedVolumeName(data, sharedVolumeFriendlyOffset)
	state.RedirectedIOReason = binary.LittleEndian.Uint64(data[reasonsOffset : reasonsOffset+8])
	state.BlockRedirectedIOReason = binary.LittleEndian.Uint64(data[reasonsOffset+8 : reasonsOffset+16])

	return state, nil
}

// sharedVolumeName decodes the WCHAR[MAX_PATH] name at offset.
func sharedVolumeName(data []byte, offset int) string {
	if offset < 0 || offset+sharedVolumeNameSize > len(data) {
		return ""
	}

	return decodeString(data[offset : offset+sharedVolumeNameSize])
}

// describeBuffer summarizes an unexpected buffer for the error message, so a
// report from a live cluster shows enough to build a parser fixture.
func describeBuffer(data []byte) string {
	prefix := data[:min(len(data), 48)]

	return fmt.Sprintf("%d bytes, starting %s", len(data), hex.EncodeToString(prefix))
}
