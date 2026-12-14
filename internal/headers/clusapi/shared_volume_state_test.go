// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

package clusapi

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

const testVolumeName = `\\?\Volume{D3DBADA3-448F-4C4C-BE4D-122B7F296007}\`

func putWideString(data []byte, value string) {
	for index, unit := range utf16.Encode([]rune(value)) {
		binary.LittleEndian.PutUint16(data[index*2:], unit)
	}
}

// testSharedVolumeState builds one structure of the given size: 1044 without
// reasons, 1580 packed as in [MS-CMRP], 1584 aligned as in clusapi.h.
func testSharedVolumeState(size int, node string, state uint32, redirected, blockRedirected uint64) []byte {
	data := make([]byte, size)
	putWideString(data, testVolumeName)
	putWideString(data[sharedVolumeNodeOffset:], node)
	binary.LittleEndian.PutUint32(data[sharedVolumeStateOffset:], state)

	if size == sharedVolumeStateInfoSize {
		return data
	}

	putWideString(data[sharedVolumeFriendlyOffset:], "Volume1")

	offset := sharedVolumeReasonsOffset
	if size == sharedVolumeStateInfoExAlign {
		offset = sharedVolumeStateInfoExAlign - 16
	}

	binary.LittleEndian.PutUint64(data[offset:], redirected)
	binary.LittleEndian.PutUint64(data[offset+8:], blockRedirected)

	return data
}

func testSharedVolumeValueList(entries ...[]byte) []byte {
	var list []byte

	for _, entry := range entries {
		list = binary.LittleEndian.AppendUint32(list, 0x00010001) // CLUSPROP_SYNTAX_LIST_VALUE_BINARY
		list = binary.LittleEndian.AppendUint32(list, uint32(len(entry)))
		list = append(list, entry...)

		for len(list)%4 != 0 {
			list = append(list, 0)
		}
	}

	return binary.LittleEndian.AppendUint32(list, 0)
}

func TestParseSharedVolumeStatesLayouts(t *testing.T) {
	for name, size := range map[string]int{"aligned": sharedVolumeStateInfoExAlign, "packed": sharedVolumeStateInfoExSize} {
		first := testSharedVolumeState(size, "NODE1", SharedVolumeStateActive, 0, 0)
		second := testSharedVolumeState(size, "NODE2", SharedVolumeStateActiveRedirected, 0x20, 0)

		for format, data := range map[string][]byte{"array": append(first, second...), "value list": testSharedVolumeValueList(first, second)} {
			states, err := ParseSharedVolumeStates(data)
			if err != nil {
				t.Fatalf("%s %s: %v", name, format, err)
			}

			if len(states) != 2 {
				t.Fatalf("%s %s: states = %d", name, format, len(states))
			}

			if states[0].NodeName != "NODE1" || states[0].State != SharedVolumeStateActive || !states[0].HasReasons || states[0].FriendlyName != "Volume1" {
				t.Errorf("%s %s: first = %+v", name, format, states[0])
			}

			if states[1].NodeName != "NODE2" || states[1].State != SharedVolumeStateActiveRedirected || states[1].RedirectedIOReason != 0x20 || states[1].BlockRedirectedIOReason != 0 {
				t.Errorf("%s %s: second = %+v", name, format, states[1])
			}
		}
	}
}

// TestParseSharedVolumeStatesServer2025 pins the format a four-node Storage
// Spaces Direct cluster on Windows Server 2025 returned: a 6372 byte value
// list of four CLUSPROP_SYNTAX_LIST_VALUE_BINARY entries, one aligned 1584 byte
// CLUSTER_SHARED_VOLUME_STATE_INFO_EX per node. Names are replaced; the state
// and reasons are the observed ones: file system redirected for ReFS and
// storage tiers.
func TestParseSharedVolumeStatesServer2025(t *testing.T) {
	nodes := []string{"NODE1", "NODE2", "NODE3", "NODE4"}
	entries := make([][]byte, 0, len(nodes))

	for _, node := range nodes {
		entries = append(entries, testSharedVolumeState(sharedVolumeStateInfoExAlign, node, SharedVolumeStateActiveRedirected, 0x08|0x20, 0))
	}

	data := testSharedVolumeValueList(entries...)
	if len(data) != 6372 {
		t.Fatalf("fixture has %d bytes, the cluster returned 6372", len(data))
	}

	states, err := ParseSharedVolumeStates(data)
	if err != nil {
		t.Fatal(err)
	}

	if len(states) != len(nodes) {
		t.Fatalf("got %d states, want %d", len(states), len(nodes))
	}

	for index, state := range states {
		if state.NodeName != nodes[index] || state.State != SharedVolumeStateActiveRedirected || !state.HasReasons ||
			state.RedirectedIOReason != 0x08|0x20 || state.BlockRedirectedIOReason != 0 || state.FriendlyName != "Volume1" {
			t.Errorf("state %d = %+v", index, state)
		}
	}
}

func TestParseSharedVolumeStatesWithoutReasons(t *testing.T) {
	states, err := ParseSharedVolumeStates(testSharedVolumeState(sharedVolumeStateInfoSize, "NODE1", SharedVolumeStatePaused, 0, 0))
	if err != nil {
		t.Fatal(err)
	}

	if len(states) != 1 || states[0].HasReasons || states[0].State != SharedVolumeStatePaused || states[0].NodeName != "NODE1" {
		t.Fatalf("states = %+v", states)
	}
}

func TestParseSharedVolumeStatesBlockReason(t *testing.T) {
	states, err := ParseSharedVolumeStates(testSharedVolumeState(sharedVolumeStateInfoExAlign, "NODE3", SharedVolumeStateActiveBlockRedirected, 0, 0x01))
	if err != nil {
		t.Fatal(err)
	}

	if states[0].State != SharedVolumeStateActiveBlockRedirected || states[0].BlockRedirectedIOReason != 0x01 {
		t.Fatalf("state = %+v", states[0])
	}
}

func TestParseSharedVolumeStatesEmpty(t *testing.T) {
	if states, err := ParseSharedVolumeStates(nil); err != nil || states != nil {
		t.Fatalf("states = %v, err = %v", states, err)
	}
}

func TestParseSharedVolumeStatesUnknownFormat(t *testing.T) {
	unknown := make([]byte, 1000)
	for index := range unknown {
		unknown[index] = 0xff
	}

	_, err := ParseSharedVolumeStates(unknown)
	if err == nil || !strings.Contains(err.Error(), "1000 bytes") {
		t.Fatalf("err = %v", err)
	}

	// A value list with an entry of an unknown size fails instead of guessing.
	_, err = ParseSharedVolumeStates(testSharedVolumeValueList(make([]byte, 100)))
	if err == nil {
		t.Fatal("accepted a 100 byte entry")
	}
}

func TestSharedVolumeStateVolumeGUID(t *testing.T) {
	for name, want := range map[string]string{
		testVolumeName:            "d3dbada3-448f-4c4c-be4d-122b7f296007",
		"Volume1":                 "",
		`\\?\Volume{not-a-guid}\`: "",
		`\\?\Volume{D3DBADA3-448F-4C4C-BE4D-122B7F29600Z}\`: "",
	} {
		guid, ok := SharedVolumeState{VolumeName: name}.VolumeGUID()
		if guid != want || ok != (want != "") {
			t.Errorf("%s: guid = %q, ok = %v", name, guid, ok)
		}
	}
}

func FuzzParseSharedVolumeStates(f *testing.F) {
	f.Add(testSharedVolumeState(sharedVolumeStateInfoExAlign, "NODE1", SharedVolumeStateActive, 0, 0))
	f.Add(testSharedVolumeValueList(testSharedVolumeState(sharedVolumeStateInfoExSize, "NODE1", SharedVolumeStateActive, 0, 0)))
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = ParseSharedVolumeStates(data) })
}
