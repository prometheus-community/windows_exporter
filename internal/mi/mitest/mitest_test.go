// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package mitest_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/mi/mitest"
	"github.com/stretchr/testify/require"
)

type row struct {
	Name  string   `mi:"Name"`
	Value uint64   `mi:"Value"`
	Tags  []string `mi:"Tags"`
}

const query = "SELECT Name FROM Test WHERE Value <> 1"

// TestRoundTrip records rows, an empty result and a failed run, writes and
// reads the recording, and checks that the replay returns the same.
func TestRoundTrip(t *testing.T) {
	recorder := mitest.NewRecorder()

	runs := []struct {
		rows []row
		err  error
	}{
		{rows: []row{{Name: "a<b", Value: 1<<64 - 1, Tags: []string{"x"}}, {Name: "b"}}},
		{},
		{rows: []row{{Name: "partial"}}, err: mi.MI_RESULT_ACCESS_DENIED},
	}

	for _, run := range runs {
		// Rows that dst already has are not part of the result.
		dst := []row{{Name: "before"}}
		err := recorder.Query("root/Test", query, &dst, func() error {
			dst = append(dst, run.rows...)

			return run.err
		})
		require.ErrorIs(t, err, run.err)
	}

	recorded, err := recorder.Data()
	require.NoError(t, err)

	var buf bytes.Buffer

	require.NoError(t, recorded.AppendJSON(&buf, ""))
	require.Contains(t, buf.String(), "Value <> 1")

	data, err := mitest.Parse(buf.Bytes())
	require.NoError(t, err)
	require.Equal(t, recorded, data)

	replay := mitest.NewReplay(data)

	for _, run := range runs {
		var dst []row

		// WMI ignores the case of names.
		err := replay.Query("ROOT/test", query, &dst, nil)
		require.ErrorIs(t, err, run.err)
		require.Equal(t, run.rows, dst)
	}

	var dst []row

	require.ErrorIs(t, replay.Query("root/Test", query, &dst, nil), mitest.ErrNoData)
}

func TestRecorderRejectsOtherErrors(t *testing.T) {
	recorder := mitest.NewRecorder()
	errOther := errors.New("other")

	var dst []row

	require.ErrorIs(t, recorder.Query("root/Test", query, &dst, func() error { return errOther }), errOther)

	_, err := recorder.Data()
	require.ErrorIs(t, err, errOther)
}

func TestRecorderRejectsTimeout(t *testing.T) {
	recorder := mitest.NewRecorder()

	var dst []row

	require.Error(t, recorder.Query("root/Test", query, &dst, func() error { return mi.MI_RESULT_INVALID_OPERATION_TIMEOUT }))

	_, err := recorder.Data()
	require.ErrorIs(t, err, mi.MI_RESULT_INVALID_OPERATION_TIMEOUT)
}

func TestParseRejectsDuplicateQuery(t *testing.T) {
	_, err := mitest.Parse([]byte(`{"queries":[{"namespace":"a","query":"q","results":[]},{"namespace":"A","query":"Q","results":[]}]}`))
	require.ErrorContains(t, err, "recorded twice")
}

// TestSessionUsesHook checks that no query function of a session reads from
// the host while a replay is installed.
func TestSessionUsesHook(t *testing.T) {
	application, err := mi.ApplicationInitialize()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, application.Close()) })

	session, err := application.NewSession(nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })

	type operatingSystem struct {
		Version string `mi:"Version"`
	}

	var dst []operatingSystem

	wql, err := mi.NewQuery("SELECT Version FROM Win32_OperatingSystem")
	require.NoError(t, err)

	// Restoring a nested hook brings back the outer one.
	restore := mi.SetQueryHook(mitest.NewReplay(&mitest.Data{}))
	restoreNested := mi.SetQueryHook(mitest.NewRecorder())

	require.NoError(t, session.Query(&dst, mi.NamespaceRootCIMv2, wql, time.Minute))
	require.Len(t, dst, 1)
	restoreNested()

	dst = nil

	require.ErrorIs(t, session.Query(&dst, mi.NamespaceRootCIMv2, wql, time.Minute), mitest.ErrNoData)
	require.ErrorIs(t, session.QueryUnmarshal(&dst, mi.OperationFlagsStandardRTTI, nil, mi.NamespaceRootCIMv2, mi.QueryDialectWQL, wql), mi.ErrQueryNotSupported)
	require.ErrorIs(t, session.QueryFunc(mi.NamespaceRootCIMv2, wql, time.Minute, func(*mi.Instance) error { return nil }), mi.ErrQueryNotSupported)

	_, err = session.QueryInstances(mi.OperationFlagsStandardRTTI, nil, mi.NamespaceRootCIMv2, mi.QueryDialectWQL, "SELECT Version FROM Win32_OperatingSystem")
	require.ErrorIs(t, err, mi.ErrQueryNotSupported)
	require.Empty(t, dst)

	restore()
	require.NoError(t, session.Query(&dst, mi.NamespaceRootCIMv2, wql, time.Minute))
	require.Len(t, dst, 1)
}
