// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package process

import (
	"log/slog"
	"os/exec"
	"os/user"
	"testing"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The flags store anchored expressions in the configuration of the collector.
func TestNewWithFlagsFilters(t *testing.T) {
	t.Parallel()

	app := kingpin.New("test", "test")
	c := NewWithFlags(app)

	_, err := app.Parse([]string{"--collector.process.include=foo|bar"})
	require.NoError(t, err)
	require.Equal(t, "^(?:foo|bar)$", c.config.ProcessInclude.String())
	require.Equal(t, "^(?:)$", c.config.ProcessExclude.String())
	require.True(t, c.config.ProcessInclude.MatchString("bar"))
	require.False(t, c.config.ProcessInclude.MatchString("foobar"))

	app = kingpin.New("test", "test")
	NewWithFlags(app)

	_, err = app.Parse([]string{"--collector.process.exclude=("})
	require.ErrorContains(t, err, "collector.process.exclude: error parsing regexp")
}

// The owner label must use the Windows DOMAIN\user form, as os/user reports it.
func TestGetProcessOwner(t *testing.T) {
	t.Parallel()

	currentUser, err := user.Current()
	require.NoError(t, err)

	c := &Collector{}

	owner, err := c.getProcessOwner(slog.New(slog.DiscardHandler), windows.CurrentProcess())
	require.NoError(t, err)
	require.Equal(t, currentUser.Username, owner)

	// On Windows, the Uid is the SID string.
	cached, ok := c.lookupCache.Load(currentUser.Uid)
	require.True(t, ok)
	require.Equal(t, ownerLookup{owner: owner}, cached)
}

// The command line and process group ID are read from the memory of another process.
func TestGetExtendedProcessInformation(t *testing.T) {
	t.Parallel()

	cmd := exec.CommandContext(t.Context(), "cmd.exe")
	// With /k, cmd.exe waits for input on the pipe. The process group ID of the first process in a group is its PID.
	cmd.SysProcAttr = &windows.SysProcAttr{
		CmdLine:       "cmd.exe /d /k rem test",
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}

	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		require.NoError(t, stdin.Close())

		_ = cmd.Wait()
	})

	pid := uint32(cmd.Process.Pid)

	hProcess, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, windows.CloseHandle(hProcess))
	})

	c := &Collector{config: Config{EnableCMDLine: true}}

	// Windows may set the process group ID only while the process starts.
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		cmdLine, processGroupID, err := c.getExtendedProcessInformation(hProcess)
		require.NoError(collect, err)
		require.Equal(collect, "cmd.exe /d /k rem test", cmdLine)
		require.Equal(collect, pid, processGroupID)
	}, 10*time.Second, 10*time.Millisecond)

	c.config.EnableCMDLine = false

	cmdLine, processGroupID, err := c.getExtendedProcessInformation(hProcess)
	require.NoError(t, err)
	require.Empty(t, cmdLine)
	require.Equal(t, pid, processGroupID)
}
