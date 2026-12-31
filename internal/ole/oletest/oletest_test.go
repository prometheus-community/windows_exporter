// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

package oletest_test

import (
	"bytes"
	"testing"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/ole"
	"github.com/prometheus-community/windows_exporter/internal/ole/oletest"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

type testObject struct{ ole.Object }

const (
	slotNumber = iota + 7
	slotFailure
	slotChild
	slotChildByName
	slotPut
	slotInvoke
	slotDate
	slotNoDate
	slotText
	slotCount
)

// newTestObject returns a native object. Each slotNumber call returns the next
// number, starting with 1. Its child is another such object.
func newTestObject(released *int, child *testObject) *testObject {
	var (
		methods [slotCount]uintptr
		number  int32
	)

	methods[2] = windows.NewCallback(func(uintptr) uintptr {
		*released++

		return 0
	})
	methods[slotNumber] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		number++
		*out = number

		return 0
	})
	methods[slotFailure] = windows.NewCallback(func(uintptr, *int32) uintptr { return 0x80070005 })
	methods[slotChild] = windows.NewCallback(func(_ uintptr, variant *ole.Variant, out **testObject) uintptr {
		if variant.Value != 1 {
			return 0x80070002
		}

		*out = child

		return 0
	})
	methods[slotChildByName] = windows.NewCallback(func(_, _ uintptr, out **testObject) uintptr {
		*out = child

		return 0
	})
	methods[slotPut] = windows.NewCallback(func(uintptr, uintptr) uintptr { return 0 })
	methods[slotInvoke] = windows.NewCallback(func(uintptr) uintptr { return 0 })
	methods[slotDate] = windows.NewCallback(func(_ uintptr, out *ole.Variant) uintptr {
		out.Type = 7
		out.Value = 0x40e6000000000000 // 45056.0

		return 0
	})
	methods[slotNoDate] = windows.NewCallback(func(uintptr, *ole.Variant) uintptr { return 0 })
	// A nil BSTR is an empty string.
	methods[slotText] = windows.NewCallback(func(uintptr, *uintptr) uintptr { return 0 })

	return &testObject{ole.Object{VTable: &methods[0]}}
}

// readAll calls every kind of method and returns what it read.
func readAll(t *testing.T, root *testObject) []any {
	t.Helper()

	var values []any

	for range 2 {
		number, err := root.Get[int32](slotNumber)
		require.NoError(t, err)

		values = append(values, number)
	}

	_, err := root.Get[int32](slotFailure)
	require.ErrorIs(t, err, ole.HRESULT(0x80070005))

	values = append(values, err.Error())

	_, err = root.GetObjectInt32VariantArg[testObject](slotChild, 2)
	require.ErrorIs(t, err, ole.HRESULT(0x80070002))

	child, err := root.GetObjectInt32VariantArg[testObject](slotChild, 1)
	require.NoError(t, err)

	defer child.Release()

	// A second reference to the same native object.
	named, err := root.GetObjectStringArg[testObject](slotChildByName, `\folder`)
	require.NoError(t, err)

	defer named.Release()

	for _, o := range []*testObject{child, named} {
		number, err := o.Get[int32](slotNumber)
		require.NoError(t, err)

		values = append(values, number)
	}

	require.NoError(t, root.Put(slotPut, 0xffff))
	require.NoError(t, root.PutString(slotPut, "<name>"))
	require.NoError(t, root.Invoke(slotInvoke, func(native *ole.Object, fn uintptr) error {
		return ole.ResultError(ole.Call(fn, 0))
	}))

	date, ok, err := root.GetDate(slotDate)
	require.NoError(t, err)
	require.True(t, ok)

	_, ok, err = root.GetDate(slotNoDate)
	require.NoError(t, err)
	require.False(t, ok)

	text, err := root.String(slotText)
	require.NoError(t, err)

	return append(values, date, text)
}

func TestRecordAndReplay(t *testing.T) {
	released, releasedChild := 0, 0
	native := newTestObject(&released, newTestObject(&releasedChild, nil))
	recorder := oletest.NewRecorder(oletest.ReplaceStrings(func(s string) string { return s + "replaced" }))
	restore := ole.SetHook(recorder)

	t.Cleanup(func() { restore() })

	object, err := recorder.Create("{class}", "oletest.testObject", func() (*ole.Object, error) { return &native.Object, nil })
	require.NoError(t, err)

	want := readAll(t, asTestObject(object))
	require.Equal(t, []any{int32(1), int32(2), ole.HRESULT(0x80070005).Error(), int32(1), int32(2), ole.DATE(45056), "replaced"}, want)

	_, err = recorder.Data()
	require.ErrorContains(t, err, "not released: oletest.testObject")

	object.Release()
	require.Equal(t, 1, released)
	require.Equal(t, 2, releasedChild)

	data, err := recorder.Data()
	require.NoError(t, err)

	var buf, again bytes.Buffer

	require.NoError(t, data.AppendJSON(&buf, ""))
	require.Contains(t, buf.String(), "\n            {\"slot\":7,\"value\":1},\n")
	require.Contains(t, buf.String(), `"arg":"<name>"`)

	parsed, err := oletest.Parse(buf.Bytes())
	require.NoError(t, err)
	require.NoError(t, parsed.AppendJSON(&again, ""))
	require.Equal(t, buf.String(), again.String())

	restore()

	replay := oletest.NewReplay(parsed)
	restore = ole.SetHook(replay)

	object, err = replay.Create("{class}", "", nil)
	require.NoError(t, err)
	require.Equal(t, want, readAll(t, asTestObject(object)))
	require.ErrorContains(t, replay.Err(), "not released")
	object.Release()
	require.NoError(t, replay.Err())
	require.Equal(t, 1, released, "a replay must not call the native object")
}

// TestReplayReportsMissingCalls checks that a call without a recorded result
// fails, also if the caller ignores the error.
func TestReplayReportsMissingCalls(t *testing.T) {
	data, err := oletest.Parse([]byte(`{"objects": [{"class":"{a}","type":"T","calls":[{"slot":7,"value":1},{"slot":8,"arg":"1","value":2}]}]}`))
	require.NoError(t, err)

	for name, call := range map[string]func(o *testObject) error{
		"other slot": func(o *testObject) error {
			_, err := o.Get[int32](9)

			return err
		},
		"other argument": func(o *testObject) error {
			_, err := o.GetArg[int32](8, 2)

			return err
		},
		"repeated": func(o *testObject) error {
			_, _ = o.Get[int32](7)
			_, err := o.Get[int32](7)

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			replay := oletest.NewReplay(data)
			t.Cleanup(ole.SetHook(replay))

			object, err := replay.Create("{a}", "", nil)
			require.NoError(t, err)
			require.ErrorIs(t, call(asTestObject(object)), oletest.ErrNoData)

			object.Release()
			require.ErrorIs(t, replay.Err(), oletest.ErrNoData)

			// Without the hook, the object fails instead of crashing.
			_, err = object.Method(7)
			require.ErrorIs(t, err, ole.ErrNilObject)
		})
	}

	replay := oletest.NewReplay(data)
	_, err = replay.Create("{b}", "", nil)
	require.ErrorIs(t, err, oletest.ErrNoData)
}

// TestNativeObjectBypassesHook checks that an object of a worker that outlived
// its test is still called and released natively.
func TestNativeObjectBypassesHook(t *testing.T) {
	released := 0
	native := newTestObject(&released, nil)
	replay := oletest.NewReplay(&oletest.Data{})
	recorder := oletest.NewRecorder()

	for _, hook := range []ole.Hook{replay, recorder} {
		restore := ole.SetHook(hook)
		_, err := native.Get[int32](slotNumber)

		native.Release()
		restore()
		require.NoError(t, err)
	}

	require.Equal(t, 2, released)
	require.NoError(t, replay.Err())

	_, err := recorder.Data()
	require.NoError(t, err)
}

func TestDoubleRelease(t *testing.T) {
	released := 0
	native := newTestObject(&released, nil)
	replay := oletest.NewReplay(&oletest.Data{Objects: []*oletest.Call{{Class: "{a}"}}})
	recorder := oletest.NewRecorder()

	for _, hook := range []ole.Hook{replay, recorder} {
		restore := ole.SetHook(hook)

		object, err := hook.Create("{a}", "", func() (*ole.Object, error) { return &native.Object, nil })
		if err == nil {
			object.Release()
			object.Release()
		}

		restore()
		require.NoError(t, err)
	}

	require.Equal(t, 1, released)
	require.ErrorContains(t, replay.Err(), "already released")

	_, err := recorder.Data()
	require.ErrorContains(t, err, "already released")
}

func TestParseRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	_, err := oletest.Parse([]byte(`{"objects": [{"other": 1}]}`))
	require.Error(t, err)
}

func asTestObject(o *ole.Object) *testObject { return (*testObject)(unsafe.Pointer(o)) }
