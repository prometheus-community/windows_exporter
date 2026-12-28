// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package apitest records and replays the results of functions that use
// [apihook.Call]. Most tests use it through the package testfixture.
package apitest

import (
	"bytes"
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

// Function holds the results of a function in the order it was called.
type Function struct {
	Name    string   `json:"name"`
	Results []Result `json:"results"`
}

// Result is the result of one call. A failed call can have a value too.
type Result struct {
	// Error is the text of the returned error.
	Error string `json:"error,omitempty"`
	// Errno is the Windows error code that the error wraps, or 0.
	Errno uint32 `json:"errno,omitempty"`
	// Value is the returned value, or nil if the function returns only an error.
	Value json.RawMessage `json:"value,omitempty"`
}

// replayedError has the text of a recorded error and wraps its code.
type replayedError struct {
	text  string
	errno windows.Errno
}

func (e *replayedError) Error() string { return e.text }

func (e *replayedError) Unwrap() error {
	if e.errno == 0 {
		return nil
	}

	return e.errno
}

// Parse reads data written by [Data.AppendJSON].
func Parse(b []byte) (*Data, error) {
	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to parse API data: %w", err)
	}

	seen := map[string]bool{}

	for _, function := range data.Functions {
		if seen[function.Name] {
			return nil, fmt.Errorf("function %s is recorded twice", function.Name)
		}

		seen[function.Name] = true
	}

	return &data, nil
}

// RecorderOption configures a [Recorder].
type RecorderOption func(*Recorder)

// KeepElements drops the elements of the slice that the function name returns
// for which keep is false. The test that records does not see them either.
func KeepElements[T any](name string, keep func(T) bool) RecorderOption {
	return func(r *Recorder) {
		r.filters[name] = func(dst any) error {
			elements, ok := dst.(*[]T)
			if !ok {
				return fmt.Errorf("function %s returns %T, but the filter expects %T", name, dst, elements)
			}

			*elements = slices.DeleteFunc(*elements, func(element T) bool { return !keep(element) })

			return nil
		}
	}
}

// Recorder is an [apihook.Hook] that calls the functions and records their
// results.
type Recorder struct {
	filters map[string]func(dst any) error

	mu      sync.Mutex
	results map[string][]Result
	err     error
}

var _ apihook.Hook = (*Recorder)(nil)

// NewRecorder returns an empty Recorder.
func NewRecorder(opts ...RecorderOption) *Recorder {
	r := &Recorder{filters: map[string]func(dst any) error{}, results: map[string][]Result{}}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Call implements [apihook.Hook].
func (r *Recorder) Call(name string, dst any, run func() error) error {
	runErr := run()

	r.mu.Lock()
	defer r.mu.Unlock()

	if filter, ok := r.filters[name]; ok {
		r.err = errors.Join(r.err, filter(dst))
	}

	var result Result

	if runErr != nil {
		result.Error = runErr.Error()

		if errno, ok := errors.AsType[windows.Errno](runErr); ok {
			result.Errno = uint32(errno)
		}
	}

	if _, ok := dst.(*struct{}); !ok {
		value, err := marshal(dst)
		if err != nil {
			r.err = errors.Join(r.err, fmt.Errorf("the result of %s cannot be recorded: %w", name, err))
		}

		result.Value = value
	}

	r.results[name] = append(r.results[name], result)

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

	for name, results := range r.results {
		data.Functions = append(data.Functions, Function{Name: name, Results: slices.Clone(results)})
	}

	slices.SortFunc(data.Functions, func(a, b Function) int { return strings.Compare(a.Name, b.Name) })

	return data, nil
}

// Replay is an [apihook.Hook] that returns recorded results. It never calls a
// function: one that was not recorded fails with [ErrNoData].
type Replay struct {
	mu      sync.Mutex
	results map[string][]Result
}

var _ apihook.Hook = (*Replay)(nil)

// NewReplay returns a Replay of data.
func NewReplay(data *Data) *Replay {
	r := &Replay{results: map[string][]Result{}}

	for _, function := range data.Functions {
		r.results[function.Name] = function.Results
	}

	return r
}

// Call implements [apihook.Hook].
func (r *Replay) Call(name string, dst any, _ func() error) error {
	r.mu.Lock()

	results := r.results[name]
	if len(results) == 0 {
		r.mu.Unlock()

		return fmt.Errorf("function %s: %w", name, ErrNoData)
	}

	r.results[name] = results[1:]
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
		return &replayedError{text: result.Error, errno: windows.Errno(result.Errno)}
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

	if result.Errno != 0 {
		nl(5)
		fmt.Fprintf(buf, `"errno": %d,`, result.Errno)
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
