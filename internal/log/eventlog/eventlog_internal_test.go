// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package eventlog

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/promslog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/svc/eventlog"
)

// fakeEventLog records the events it receives and fails every use after Close,
// like a closed event log handle.
type fakeEventLog struct {
	mu     sync.Mutex
	events []string
	closes int
}

func (f *fakeEventLog) record(level, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.closes > 0 {
		return os.ErrInvalid
	}

	f.events = append(f.events, level+": "+msg)

	return nil
}

func (f *fakeEventLog) Info(_ uint32, msg string) error    { return f.record("info", msg) }
func (f *fakeEventLog) Warning(_ uint32, msg string) error { return f.record("warning", msg) }
func (f *fakeEventLog) Error(_ uint32, msg string) error   { return f.record("error", msg) }

func (f *fakeEventLog) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closes++

	return nil
}

func TestWriterLevels(t *testing.T) {
	t.Parallel()

	handle := &fakeEventLog{}
	writer := &Writer{handle: handle}

	for _, line := range []string{
		"time=2026-10-15T14:03:05Z level=INFO msg=started\n",
		"time=2026-10-15T14:03:05Z level=WARN msg=slow\n",
		"time=2026-10-15T14:03:05Z level=ERROR msg=failed\n",
	} {
		n, err := writer.Write([]byte(line))
		require.NoError(t, err)
		require.Equal(t, len(line), n)
	}

	require.Equal(t, []string{"info: msg=started", "warning: msg=slow", "error: msg=failed"}, handle.events)
}

// TestWriterLoggerLevels checks the event types of both log formats as written
// by the logger that the exporter uses.
func TestWriterLoggerLevels(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"logfmt", "json"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			logFormat := promslog.NewFormat()
			require.NoError(t, logFormat.Set(format))

			handle := &fakeEventLog{}
			logger := promslog.New(&promslog.Config{
				Format: logFormat,
				Style:  promslog.SlogStyle,
				Writer: &Writer{handle: handle},
			})

			logger.Info(`mentions level=ERROR and "level":"ERROR"`)
			logger.Warn("slow")
			logger.Error("failed")

			require.Len(t, handle.events, 3)
			require.Regexp(t, "^info: ", handle.events[0])
			require.Regexp(t, "^warning: .*slow", handle.events[1])
			require.Regexp(t, "^error: .*failed", handle.events[2])
		})
	}
}

// TestWriterLongMessage checks that a message never exceeds maxMessageLength,
// which counts UTF-16 code units.
func TestWriterLongMessage(t *testing.T) {
	t.Parallel()

	const room = maxMessageLength - len(truncatedSuffix)

	for _, tc := range []struct {
		name     string
		msg      string
		expected string
	}{
		{"at the limit", strings.Repeat("a", maxMessageLength), strings.Repeat("a", maxMessageLength)},
		{"above the limit", strings.Repeat("a", maxMessageLength+1), strings.Repeat("a", room) + truncatedSuffix},
		{"more bytes than code units", strings.Repeat("€", maxMessageLength), strings.Repeat("€", maxMessageLength)},
		// The room is an odd number, so its end is inside a surrogate pair.
		{"surrogate pairs", strings.Repeat("😀", maxMessageLength), strings.Repeat("😀", room/2) + truncatedSuffix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handle := &fakeEventLog{}
			writer := &Writer{handle: handle}
			line := "time=2026-10-15T14:03:05Z level=ERROR " + tc.msg + "\n"

			n, err := writer.Write([]byte(line))
			require.NoError(t, err)
			require.Equal(t, len(line), n)

			require.Len(t, handle.events, 1)
			require.Equal(t, "error: "+tc.expected, handle.events[0])
		})
	}
}

// TestWriterLongMessageStored reads a shortened message back from the event log,
// because Windows can drop a message that is too long without an error.
func TestWriterLongMessageStored(t *testing.T) {
	t.Parallel()

	source := fmt.Sprintf("windows_exporter_test_%d", os.Getpid())

	handle, err := eventlog.Open(source)
	require.NoError(t, err)

	writer := NewEventLogWriter(handle)

	t.Cleanup(func() { require.NoError(t, writer.Close()) })

	_, err = writer.Write([]byte("level=INFO msg=" + strings.Repeat("a", 2*maxMessageLength)))
	require.NoError(t, err)

	query := fmt.Sprintf("*[System[Provider[@Name='%s']]]", source)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		out, err := exec.CommandContext(t.Context(), "wevtutil.exe", "query-events", "Application", "/query:"+query, "/format:xml").CombinedOutput() //nolint:gosec // The only variable is the process ID.
		assert.NoError(c, err)
		assert.Contains(c, string(out), "aaa"+truncatedSuffix)
	}, 30*time.Second, 500*time.Millisecond)
}

func TestWriterWriteAfterClose(t *testing.T) {
	t.Parallel()

	handle := &fakeEventLog{}
	writer := &Writer{handle: handle}

	require.NoError(t, writer.Close())
	require.NoError(t, writer.Close(), "a second Close is a no-op")
	require.Equal(t, 1, handle.closes, "the handle must be closed once")

	n, err := writer.Write([]byte("level=INFO msg=late\n"))
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, n)
	require.Empty(t, handle.events)
}

func TestWriterConcurrentClose(t *testing.T) {
	t.Parallel()

	handle := &fakeEventLog{}
	writer := &Writer{handle: handle}

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 100 {
				// A write either reaches the open handle or fails with os.ErrClosed.
				if _, err := writer.Write([]byte("level=INFO msg=x\n")); err != nil {
					require.ErrorIs(t, err, os.ErrClosed)
				}
			}
		})
	}

	wg.Go(func() {
		require.NoError(t, writer.Close())
	})

	wg.Wait()

	require.Equal(t, 1, handle.closes)
}
