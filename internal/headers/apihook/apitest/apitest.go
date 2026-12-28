// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package apitest records and replays the results of functions that use
// [apihook.Call]. Most tests use it through the package testfixture.
package apitest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"golang.org/x/sys/windows"
)

// ErrNoData is returned by a [Replay] for a call that was not recorded.
var ErrNoData = errors.New("no recorded data")

// Data is the recorded data.
type Data struct {
	Functions []Function `json:"functions"`
}

// Function holds the results of a function, called with the same argument, in
// the order of the calls.
type Function struct {
	Name    string   `json:"name"`
	Arg     string   `json:"arg,omitempty"`
	Results []Result `json:"results"`
}

// Result is the result of one call. A failed call can have a value too.
//
// Of an error, only the text, the Windows error codes and whether it is
// [errors.ErrUnsupported] are kept. [errors.Is] with any other error is false
// in a replay.
type Result struct {
	// Error is the text of the returned error.
	Error string `json:"error,omitempty"`
	// Errnos are the Windows error codes that the error wraps.
	Errnos []uint32 `json:"errnos,omitempty"`
	// Unsupported reports whether the error is [errors.ErrUnsupported].
	Unsupported bool `json:"unsupported,omitempty"`
	// Value is the returned value, or nil if the function returns only an error.
	Value json.RawMessage `json:"value,omitempty"`
}

type functionKey struct {
	name, arg string
}

// replayedError has the text of a recorded error and wraps what was kept of it.
type replayedError struct {
	text string
	kept []error
}

func (e *replayedError) Error() string { return e.text }

func (e *replayedError) Unwrap() []error { return e.kept }

// errnos returns the Windows error codes in the tree of err.
func errnos(err error) []uint32 {
	if errno, ok := err.(windows.Errno); ok { //nolint:errorlint // The tree is walked here.
		return []uint32{uint32(errno)}
	}

	switch wrapped := err.(type) { //nolint:errorlint // The tree is walked here.
	case interface{ Unwrap() error }:
		return errnos(wrapped.Unwrap())
	case interface{ Unwrap() []error }:
		var codes []uint32
		for _, cause := range wrapped.Unwrap() {
			codes = append(codes, errnos(cause)...)
		}

		return codes
	default:
		return nil
	}
}

// Parse reads data written by [Data.AppendJSON].
func Parse(b []byte) (*Data, error) {
	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to parse API data: %w", err)
	}

	seen := map[functionKey]bool{}

	for _, function := range data.Functions {
		key := functionKey{function.Name, function.Arg}
		if seen[key] {
			return nil, fmt.Errorf("function %s(%s) is recorded twice", function.Name, function.Arg)
		}

		seen[key] = true
	}

	return &data, nil
}

// RecorderOption configures a [Recorder].
type RecorderOption func(*Recorder)

// KeepElements drops the elements of the slice that the function name returns
// for which keep is false. The test that records does not see them either. The
// recording fails if the function is never called, e.g. after it was renamed,
// because it would hold what the filter should drop.
func KeepElements[T any](name string, keep func(T) bool) RecorderOption {
	return func(r *Recorder) {
		r.filters[name] = append(r.filters[name], func(dst any) error {
			elements, ok := dst.(*[]T)
			if !ok {
				return fmt.Errorf("function %s returns %T, but the filter expects %T", name, dst, elements)
			}

			// The function may keep its slice, so filter a copy.
			*elements = slices.DeleteFunc(slices.Clone(*elements), func(element T) bool { return !keep(element) })

			return nil
		})
	}
}

// Recorder is an [apihook.Hook] that calls the functions and records their
// results.
type Recorder struct {
	filters map[string][]func(dst any) error

	mu      sync.Mutex
	results map[functionKey][]Result
	err     error
}

var _ apihook.Hook = (*Recorder)(nil)

// NewRecorder returns an empty Recorder.
func NewRecorder(opts ...RecorderOption) *Recorder {
	r := &Recorder{filters: map[string][]func(dst any) error{}, results: map[functionKey][]Result{}}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Call implements [apihook.Hook].
func (r *Recorder) Call(name, arg string, dst any, run func() error) error {
	runErr := run()

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, filter := range r.filters[name] {
		r.err = errors.Join(r.err, filter(dst))
	}

	var result Result

	if runErr != nil {
		result.Error = runErr.Error()

		result.Errnos = errnos(runErr)
		result.Unsupported = errors.Is(runErr, errors.ErrUnsupported)

		// A timeout says nothing about the data source, and a collector
		// that only logs it would leave an incomplete recording behind.
		if errors.Is(runErr, context.DeadlineExceeded) {
			r.err = errors.Join(r.err, fmt.Errorf("%s timed out: %w", name, runErr))
		}
	}

	if _, ok := dst.(*struct{}); !ok {
		value, err := marshal(dst)
		if err != nil {
			r.err = errors.Join(r.err, fmt.Errorf("the result of %s cannot be recorded: %w", name, err))
		}

		result.Value = value
	}

	key := functionKey{name, arg}
	r.results[key] = append(r.results[key], result)

	return runErr
}

// Data returns the recorded results, sorted by function. It fails if a result
// could not be recorded.
func (r *Recorder) Data() (*Data, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return nil, r.err
	}

	data := &Data{}
	called := map[string]bool{}

	for key, results := range r.results {
		called[key.name] = true
		data.Functions = append(data.Functions, Function{Name: key.name, Arg: key.arg, Results: slices.Clone(results)})
	}

	for name := range r.filters {
		if !called[name] {
			return nil, fmt.Errorf("the filter for %s was not used, because the function was not called", name)
		}
	}

	slices.SortFunc(data.Functions, func(a, b Function) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Arg, b.Arg))
	})

	return data, nil
}

// Replay is an [apihook.Hook] that returns recorded results. It never calls a
// function: one that was not recorded fails with [ErrNoData].
type Replay struct {
	mu      sync.Mutex
	results map[functionKey][]Result
	called  map[functionKey]bool
}

var _ apihook.Hook = (*Replay)(nil)

// NewReplay returns a Replay of data.
func NewReplay(data *Data) *Replay {
	r := &Replay{results: map[functionKey][]Result{}, called: map[functionKey]bool{}}

	for _, function := range data.Functions {
		r.results[functionKey{function.Name, function.Arg}] = function.Results
	}

	return r
}

// Unused returns the recorded functions that were never called. One of them may
// have lost its hook, so the test reads the host.
func (r *Replay) Unused() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var unused []string

	for key := range r.results {
		if !r.called[key] {
			unused = append(unused, fmt.Sprintf("%s(%s)", key.name, key.arg))
		}
	}

	slices.Sort(unused)

	return unused
}

// Call implements [apihook.Hook].
func (r *Replay) Call(name, arg string, dst any, _ func() error) error {
	key := functionKey{name, arg}

	r.mu.Lock()

	results := r.results[key]
	if len(results) == 0 {
		r.mu.Unlock()

		return fmt.Errorf("function %s(%s): %w", name, arg, ErrNoData)
	}

	r.results[key] = results[1:]
	r.called[key] = true
	r.mu.Unlock()

	result := results[0]

	if result.Value != nil {
		decoder := json.NewDecoder(bytes.NewReader(result.Value))
		decoder.DisallowUnknownFields()

		if err := decoder.Decode(dst); err != nil {
			return fmt.Errorf("failed to replay the result of %s: %w", name, err)
		}
	}

	if result.Error != "" {
		replayed := &replayedError{text: result.Error}

		for _, errno := range result.Errnos {
			replayed.kept = append(replayed.kept, windows.Errno(errno))
		}

		if result.Unsupported {
			replayed.kept = append(replayed.kept, errors.ErrUnsupported)
		}

		return replayed
	}

	return nil
}

// AppendJSON writes the data with one element of a returned slice per line, so
// a changed value is a small diff. indent is the indentation of the line that
// buf ends with.
func (d *Data) AppendJSON(buf *bytes.Buffer, indent string) error {
	nl := func(level int) {
		buf.WriteByte('\n')
		buf.WriteString(indent)
		buf.WriteString(strings.Repeat("    ", level))
	}

	buf.WriteString("{")
	nl(1)
	buf.WriteString(`"functions": [`)

	for i, function := range d.Functions {
		writeSeparator(buf, i)
		nl(2)
		buf.WriteString("{")
		nl(3)

		name, err := marshal(function.Name)
		if err != nil {
			return err
		}

		fmt.Fprintf(buf, `"name": %s,`, name)

		if function.Arg != "" {
			arg, err := marshal(function.Arg)
			if err != nil {
				return err
			}

			nl(3)
			fmt.Fprintf(buf, `"arg": %s,`, arg)
		}

		nl(3)
		buf.WriteString(`"results": [`)

		for j, result := range function.Results {
			writeSeparator(buf, j)
			nl(4)

			if err := appendResult(buf, nl, result); err != nil {
				return err
			}
		}

		nl(3)
		buf.WriteString("]")
		nl(2)
		buf.WriteString("}")
	}

	nl(1)
	buf.WriteString("]")
	nl(0)
	buf.WriteString("}")

	return nil
}

func appendResult(buf *bytes.Buffer, nl func(level int), result Result) error {
	var elements []json.RawMessage

	// Only a slice with elements is split into lines.
	if json.Unmarshal(result.Value, &elements) != nil || len(elements) == 0 {
		b, err := marshal(result)
		if err != nil {
			return err
		}

		buf.Write(b)

		return nil
	}

	buf.WriteString("{")

	if result.Error != "" {
		text, err := marshal(result.Error)
		if err != nil {
			return err
		}

		nl(5)
		fmt.Fprintf(buf, `"error": %s,`, text)
	}

	if len(result.Errnos) > 0 {
		codes, err := marshal(result.Errnos)
		if err != nil {
			return err
		}

		nl(5)
		fmt.Fprintf(buf, `"errnos": %s,`, codes)
	}

	if result.Unsupported {
		nl(5)
		buf.WriteString(`"unsupported": true,`)
	}

	nl(5)
	buf.WriteString(`"value": [`)

	for i, element := range elements {
		writeSeparator(buf, i)
		nl(6)
		buf.Write(element)
	}

	nl(5)
	buf.WriteString("]")
	nl(4)
	buf.WriteString("}")

	return nil
}

func writeSeparator(buf *bytes.Buffer, i int) {
	if i > 0 {
		buf.WriteByte(',')
	}
}

// marshal encodes v on one line without escaping <, > and &.
func marshal(v any) (json.RawMessage, error) {
	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSpace(buf.Bytes()), nil
}
