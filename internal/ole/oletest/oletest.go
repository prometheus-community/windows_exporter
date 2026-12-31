// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

// Package oletest records and replays the calls of COM interfaces that are made
// through [ole.Object]. Most tests use it through the package testfixture.
package oletest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/prometheus-community/windows_exporter/internal/ole"
)

// ErrNoData is returned by a [Replay] for a call that was not recorded.
var ErrNoData = errors.New("no recorded data")

var errReleased = errors.New("release of a COM object that was already released")

// Data is the recorded data: the created objects, in the order of their
// creation.
type Data struct {
	Objects []*Call `json:"objects"`
}

// Call is one call of a method, or the creation of an object.
type Call struct {
	// Class is the class ID of a created object.
	Class string `json:"class,omitempty"`
	// Slot is the position of the called method in the vtable.
	Slot uintptr `json:"slot,omitempty"`
	// Arg is the input of the call.
	Arg string `json:"arg,omitempty"`
	// Error is the text of the returned error.
	Error string `json:"error,omitempty"`
	// HRESULT is the result code that the error wraps.
	HRESULT uint32 `json:"hresult,omitempty"`
	// Value is the returned value.
	Value json.RawMessage `json:"value,omitempty"`
	// Type is the Go type of the returned object. It only helps to read a
	// recording.
	Type string `json:"type,omitempty"`
	// Calls are the calls of the returned object.
	Calls []*Call `json:"calls,omitempty"`
}

func (c *Call) String() string {
	if c.Class != "" {
		return "create " + c.Class
	}

	return fmt.Sprintf("slot %d(%s)", c.Slot, c.Arg)
}

// is reports whether both are the same call, whatever they return.
func (c *Call) is(other *Call) bool {
	return c.Class == other.Class && c.Slot == other.Slot && c.Arg == other.Arg
}

// replayedError has the text of a recorded error and wraps its result code.
type replayedError struct {
	text    string
	hresult ole.HRESULT
}

func (e *replayedError) Error() string { return e.text }

func (e *replayedError) Unwrap() error {
	if e.hresult == 0 {
		return nil
	}

	return e.hresult
}

func (c *Call) err() error {
	if c.Error == "" {
		return nil
	}

	return &replayedError{text: c.Error, hresult: ole.HRESULT(c.HRESULT)}
}

func (c *Call) setError(err error) {
	if err == nil {
		return
	}

	c.Error = err.Error()

	if hresult, ok := errors.AsType[ole.HRESULT](err); ok {
		c.HRESULT = uint32(hresult)
	}
}

// Parse reads data written by [Data.AppendJSON].
func Parse(b []byte) (*Data, error) {
	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to parse OLE data: %w", err)
	}

	return &data, nil
}

// object is the state of an object that a hook returned.
type object struct {
	// call returned the object.
	call *Call
	// native is the interface that a [Recorder] calls.
	native *ole.Object
}

// RecorderOption configures a [Recorder].
type RecorderOption func(*Recorder)

// ReplaceStrings replaces every string that a method returns with the result
// of replace, to keep private data out of a recording. The test that records
// sees the replaced strings too. Inputs of calls and errors are not replaced.
func ReplaceStrings(replace func(string) string) RecorderOption {
	return func(r *Recorder) {
		r.replace = append(r.replace, replace)
	}
}

// Recorder is an [ole.Hook] that makes the native calls and records them.
type Recorder struct {
	replace []func(string) string

	mu      sync.Mutex
	data    Data
	objects map[*ole.Object]*object
	err     error
}

var _ ole.Hook = (*Recorder)(nil)

// NewRecorder returns an empty Recorder.
func NewRecorder(opts ...RecorderOption) *Recorder {
	r := &Recorder{objects: map[*ole.Object]*object{}}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Create implements [ole.Hook].
func (r *Recorder) Create(class, typeName string, run func() (*ole.Object, error)) (*ole.Object, error) {
	native, err := run()
	call := &Call{Class: class}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.data.Objects = append(r.data.Objects, call)

	return r.wrap(call, typeName, native, err)
}

// Object implements [ole.Hook].
func (r *Recorder) Object(o *ole.Object, slot uintptr, arg, typeName string, run func(*ole.Object) (*ole.Object, error)) (*ole.Object, error) {
	parent, err := r.lookup(o)
	if err != nil {
		return nil, err
	}

	native, err := run(parent.native)
	call := &Call{Slot: slot, Arg: arg}

	r.mu.Lock()
	defer r.mu.Unlock()

	parent.call.Calls = append(parent.call.Calls, call)

	return r.wrap(call, typeName, native, err)
}

// wrap completes call and returns the object that stands for native.
func (r *Recorder) wrap(call *Call, typeName string, native *ole.Object, err error) (*ole.Object, error) {
	if err != nil {
		call.setError(err)

		return nil, err
	}

	call.Type = shortTypeName(typeName)

	// A new object for each result tells apart references to the same interface.
	o := &ole.Object{}
	r.objects[o] = &object{call: call, native: native}

	return o, nil
}

// Value implements [ole.Hook].
func (r *Recorder) Value(o *ole.Object, slot uintptr, arg string, dst any, run func(*ole.Object) error) error {
	parent, err := r.lookup(o)
	if err != nil {
		return err
	}

	runErr := run(parent.native)

	if text, ok := dst.(*string); ok && runErr == nil {
		for _, replace := range r.replace {
			*text = replace(*text)
		}
	}

	call := &Call{Slot: slot, Arg: arg}
	call.setError(runErr)

	if dst != nil && runErr == nil {
		call.Value, err = marshal(dst)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if err != nil {
		r.err = errors.Join(r.err, fmt.Errorf("the result of %s cannot be recorded: %w", call, err))
	}

	parent.call.Calls = append(parent.call.Calls, call)

	return runErr
}

// Release implements [ole.Hook].
func (r *Recorder) Release(o *ole.Object, run func(*ole.Object)) {
	r.mu.Lock()
	released, ok := r.objects[o]
	delete(r.objects, o)

	if !ok {
		r.err = errors.Join(r.err, errReleased)
	}

	r.mu.Unlock()

	if ok {
		run(released.native)
	}
}

func (r *Recorder) lookup(o *ole.Object) (*object, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	found, ok := r.objects[o]
	if !ok {
		err := errors.New("call of a COM object that was released or not created while recording")
		r.err = errors.Join(r.err, err)

		return nil, err
	}

	return found, nil
}

// Data returns the recorded calls. It fails if a call could not be recorded,
// or if an object was not released.
func (r *Recorder) Data() (*Data, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := errors.Join(r.err, unreleased(r.objects)); err != nil {
		return nil, err
	}

	return &r.data, nil
}

// Replay is an [ole.Hook] that returns recorded results. It never calls
// Windows: a call that was not recorded fails with [ErrNoData]. Equal calls of
// an object return their results in the recorded order; the order of different
// calls does not matter.
type Replay struct {
	mu      sync.Mutex
	created *object
	objects map[*ole.Object]*object
	used    map[*Call]bool
	err     error
}

var _ ole.Hook = (*Replay)(nil)

// NewReplay returns a Replay of data.
func NewReplay(data *Data) *Replay {
	return &Replay{
		created: &object{call: &Call{Calls: data.Objects}},
		objects: map[*ole.Object]*object{},
		used:    map[*Call]bool{},
	}
}

// Err returns the calls that were not recorded and the objects that were not
// released. Collectors log and skip some errors, so a test has to check it.
func (r *Replay) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	return errors.Join(r.err, unreleased(r.objects))
}

// Create implements [ole.Hook].
func (r *Replay) Create(class, _ string, _ func() (*ole.Object, error)) (*ole.Object, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.object(r.created, &Call{Class: class})
}

// Object implements [ole.Hook].
func (r *Replay) Object(o *ole.Object, slot uintptr, arg, _ string, _ func(*ole.Object) (*ole.Object, error)) (*ole.Object, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.object(r.objects[o], &Call{Slot: slot, Arg: arg})
}

func (r *Replay) object(parent *object, wanted *Call) (*ole.Object, error) {
	call, err := r.next(parent, wanted)
	if err != nil {
		return nil, err
	}

	if err := call.err(); err != nil {
		return nil, err
	}

	o := &ole.Object{}
	r.objects[o] = &object{call: call}

	return o, nil
}

// Value implements [ole.Hook].
func (r *Replay) Value(o *ole.Object, slot uintptr, arg string, dst any, _ func(*ole.Object) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	call, err := r.next(r.objects[o], &Call{Slot: slot, Arg: arg})
	if err != nil {
		return err
	}

	if err := call.err(); err != nil {
		return err
	}

	if dst == nil {
		return nil
	}

	if err := json.Unmarshal(call.Value, dst); err != nil {
		err = fmt.Errorf("failed to replay the result of %s: %w", call, err)
		r.err = errors.Join(r.err, err)

		return err
	}

	return nil
}

// Release implements [ole.Hook].
func (r *Replay) Release(o *ole.Object, _ func(*ole.Object)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.objects[o]; !ok {
		r.err = errors.Join(r.err, errReleased)
	}

	delete(r.objects, o)
}

// next returns the first call of parent that equals wanted and was not
// replayed yet.
func (r *Replay) next(parent *object, wanted *Call) (*Call, error) {
	if parent == nil {
		err := fmt.Errorf("%s of a COM object that was released or not created in the replay", wanted)
		r.err = errors.Join(r.err, err)

		return nil, err
	}

	for _, call := range parent.call.Calls {
		if !r.used[call] && call.is(wanted) {
			r.used[call] = true

			return call, nil
		}
	}

	err := fmt.Errorf("%s of %s: %w", wanted, parent.call.Type, ErrNoData)
	r.err = errors.Join(r.err, err)

	return nil, err
}

func unreleased(objects map[*ole.Object]*object) error {
	if len(objects) == 0 {
		return nil
	}

	types := make([]string, 0, len(objects))
	for _, o := range objects {
		types = append(types, o.call.Type)
	}

	slices.Sort(types)

	return fmt.Errorf("COM objects were not released: %s", strings.Join(types, ", "))
}

// AppendJSON writes the data with one call per line. indent is the indentation
// of the line that buf ends with.
func (d *Data) AppendJSON(buf *bytes.Buffer, indent string) error {
	buf.WriteString("{\n" + indent + `    "objects": [`)

	if err := appendCalls(buf, indent+"    ", d.Objects); err != nil {
		return err
	}

	buf.WriteString("]\n" + indent + "}")

	return nil
}

// appendCalls writes the elements of an array that starts on a line with the
// indentation indent.
func appendCalls(buf *bytes.Buffer, indent string, calls []*Call) error {
	for i, call := range calls {
		if i > 0 {
			buf.WriteByte(',')
		}

		buf.WriteString("\n" + indent + "    ")

		line := *call
		line.Calls = nil

		b, err := marshal(line)
		if err != nil {
			return err
		}

		if len(call.Calls) == 0 {
			buf.Write(b)

			continue
		}

		buf.Write(bytes.TrimSuffix(b, []byte("}")))
		buf.WriteString(`,"calls":[`)

		if err := appendCalls(buf, indent+"    ", call.Calls); err != nil {
			return err
		}

		buf.WriteString("]}")
	}

	if len(calls) > 0 {
		buf.WriteString("\n" + indent)
	}

	return nil
}

var packagePath = regexp.MustCompile(`[^\[\],]*/`)

// shortTypeName removes the package paths from the type arguments of name.
func shortTypeName(name string) string { return packagePath.ReplaceAllString(name, "") }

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
