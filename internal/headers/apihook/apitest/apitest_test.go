// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package apitest_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"github.com/prometheus-community/windows_exporter/internal/headers/apihook/apitest"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

type item struct {
	Name  string
	Value float64
}

// TestRoundTrip records results, writes and reads the recording, and checks
// that the replay returns the same without calling the functions.
//
//nolint:paralleltest // installs a process-wide hook.
func TestRoundTrip(t *testing.T) {
	errDenied := fmt.Errorf("scope <a>: %w", windows.ERROR_ACCESS_DENIED)

	calls := []struct {
		items []item
		err   error
	}{
		{items: []item{{Name: "a", Value: 1.5}, {Name: "dropped"}, {Name: "b"}}},
		{items: []item{}},
		{items: []item{{Name: "partial"}}, err: errDenied},
		{err: errors.New("no code")},
	}

	recorder := apitest.NewRecorder(apitest.KeepElements("test.Items", func(i item) bool { return i.Name != "dropped" }))
	restore := apihook.Set(recorder)

	recorded := make([][]item, 0, len(calls))

	for _, call := range calls {
		items, err := apihook.Call("test.Items", func() ([]item, error) { return call.items, call.err })
		require.ErrorIs(t, err, call.err)

		recorded = append(recorded, items)
	}

	require.Equal(t, []item{{Name: "a", Value: 1.5}, {Name: "b"}}, recorded[0])
	require.NoError(t, apihook.Do("test.Load", func() error { return nil }))
	restore()

	data, err := recorder.Data()
	require.NoError(t, err)

	var buf bytes.Buffer

	require.NoError(t, data.AppendJSON(&buf, ""))

	parsed, err := apitest.Parse(buf.Bytes())
	require.NoError(t, err)

	t.Cleanup(apihook.Set(apitest.NewReplay(parsed)))

	unexpected := func() ([]item, error) {
		t.Error("the replay called the function")

		return nil, nil
	}

	for i, call := range calls {
		items, err := apihook.Call("test.Items", unexpected)
		require.Equal(t, recorded[i], items)

		if call.err == nil {
			require.NoError(t, err)
		} else {
			require.EqualError(t, err, call.err.Error())
		}

		require.Equal(t, errors.Is(call.err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_ACCESS_DENIED))
	}

	require.NoError(t, apihook.Do("test.Load", func() error { return errors.New("the replay called the function") }))

	_, err = apihook.Call("test.Items", unexpected)
	require.ErrorIs(t, err, apitest.ErrNoData)
}

func TestKeepElementsRejectsOtherType(t *testing.T) {
	t.Parallel()

	recorder := apitest.NewRecorder(apitest.KeepElements("test.Items", func(string) bool { return true }))

	var items []item

	require.NoError(t, recorder.Call("test.Items", &items, func() error { return nil }))

	_, err := recorder.Data()
	require.ErrorContains(t, err, "the filter expects")
}

func TestParseRejectsDuplicateFunction(t *testing.T) {
	t.Parallel()

	_, err := apitest.Parse([]byte(`{"functions":[{"name":"a","results":[]},{"name":"a","results":[]}]}`))
	require.ErrorContains(t, err, "recorded twice")
}
