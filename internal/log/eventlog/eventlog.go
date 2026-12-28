// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package eventlog provides a Logger that writes to Windows Event Log.
package eventlog

import (
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf16"

	"golang.org/x/sys/windows/svc/eventlog"
)

const (
	// maxMessageLength is the longest message in UTF-16 code units. Microsoft
	// documents a limit of 31,839 for one string of ReportEventW, but the names
	// of the log and of the source can count too, and Windows may drop a longer
	// event without an error. The margin keeps clear of that.
	maxMessageLength = 30000

	truncatedSuffix = "... (truncated)"
)

// Interface guard.
var _ io.WriteCloser = (*Writer)(nil)

var (
	reStripTimeAndLevel = regexp.MustCompile(`^time=\S+ level=\S+ `)
	// reLevel matches the level at the start of a logfmt or JSON line, so that
	// a level inside the message is ignored.
	reLevel = regexp.MustCompile(`^(?:time=\S+ level=|\{"time":"[^"]*","level":")([A-Z]+)`)
)

// Writer writes log lines to the Windows event log. It is safe for concurrent
// use. After Close, Write returns os.ErrClosed.
type Writer struct {
	handle eventLog

	// mu is held for reading by Write and for writing by Close, so that
	// writes run in parallel but never use a closed handle.
	mu     sync.RWMutex
	closed bool
}

// eventLog is the part of *eventlog.Log that Writer uses.
type eventLog interface {
	Info(eid uint32, msg string) error
	Warning(eid uint32, msg string) error
	Error(eid uint32, msg string) error
	Close() error
}

// NewEventLogWriter returns a new Writer, which writes to Windows EventLog.
func NewEventLogWriter(handle *eventlog.Log) *Writer {
	return &Writer{handle: handle}
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.closed {
		return 0, os.ErrClosed
	}

	var err error

	msg := strings.TrimSpace(string(p))
	eventLogMsg := truncate(reStripTimeAndLevel.ReplaceAllString(msg, ""))

	var level string
	if match := reLevel.FindStringSubmatch(msg); match != nil {
		level = match[1]
	}

	switch level {
	case "ERROR":
		err = w.handle.Error(102, eventLogMsg)
	case "WARN":
		err = w.handle.Warning(101, eventLogMsg)
	default:
		err = w.handle.Info(100, eventLogMsg)
	}

	return len(p), err
}

// truncate shortens msg to maxMessageLength and marks it as shortened. It never
// splits a character.
func truncate(msg string) string {
	// A string has at least as many bytes as UTF-16 code units.
	if len(msg) <= maxMessageLength {
		return msg
	}

	var length, end int

	for i, r := range msg {
		if length <= maxMessageLength-len(truncatedSuffix) {
			end = i
		}

		length += utf16.RuneLen(r)
		if length > maxMessageLength {
			return msg[:end] + truncatedSuffix
		}
	}

	return msg
}

// Close releases the event log handle. Later calls do nothing.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}

	w.closed = true

	return w.handle.Close()
}
