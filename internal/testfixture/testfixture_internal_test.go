// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package testfixture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/osversion"
	"github.com/stretchr/testify/require"
)

func TestHostName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		build  uint32
		server bool
		want   string
	}{
		{build: 14393, server: true, want: "server2016"},
		{build: 17763, server: true, want: "server2019"},
		{build: 20348, server: true, want: "server2022"},
		{build: 26100, server: true, want: "server2025"},
		{build: 26100, want: "windows11"},
		{build: 19045, want: "windows10"},
		{build: 29000, server: true, want: "server-build29000"},
	} {
		require.Equal(t, tc.want, hostName(tc.build, tc.server))
	}
}

func TestRecordingName(t *testing.T) {
	t.Setenv(NameEnv, "exchange2019-cu14")

	name, err := recordingName()
	require.NoError(t, err)
	require.Equal(t, "exchange2019-cu14", name)

	t.Setenv(NameEnv, `..\name`)

	_, err = recordingName()
	require.ErrorContains(t, err, NameEnv)
}

// TestRun checks that Run replays every recording, and that a new recording
// gets its own files and leaves the others alone.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "server2019.json")

	require.NoError(t, os.WriteFile(other, []byte(`{"osBuild": 12345}`), 0o600))

	build := osversion.Build()

	var recorded, replayed []string

	body := func(t *testing.T) {
		t.Helper()

		if Recording() {
			recorded = append(recorded, filepath.Base(GoldenPath()))

			WriteWithFixture(t, GoldenPath(), []byte("metrics"))
		} else {
			replayed = append(replayed, filepath.Base(GoldenPath()))

			if GoldenPath() == filepath.Join(dir, "server2019.prom") {
				require.Equal(t, uint16(12345), osversion.Build())
			} else {
				require.Equal(t, build, osversion.Build())
			}
		}
	}

	t.Setenv(NameEnv, "new")
	t.Setenv(UpdateEnv, "1")
	Run(t, dir, body)
	require.Equal(t, []string{"new.prom"}, recorded)
	require.Equal(t, []string{"new.prom", "server2019.prom"}, replayed)
	require.FileExists(t, filepath.Join(dir, "new.json"))
	require.FileExists(t, filepath.Join(dir, "new.prom"))
	require.NoFileExists(t, filepath.Join(dir, "server2019.prom"))

	recorded, replayed = nil, nil

	t.Setenv(UpdateEnv, "")
	Run(t, dir, body)
	require.Empty(t, recorded)
	require.Equal(t, []string{"new.prom", "server2019.prom"}, replayed)
	require.Empty(t, GoldenPath())
	require.Equal(t, build, osversion.Build())
}

// TestUpdatingMetrics checks that the mode replays and does not record.
func TestUpdatingMetrics(t *testing.T) {
	t.Setenv(UpdateEnv, "metrics")
	require.True(t, UpdatingMetrics())
	require.False(t, Updating())

	t.Setenv(UpdateEnv, "1")
	require.False(t, UpdatingMetrics())
	require.True(t, Updating())
}
