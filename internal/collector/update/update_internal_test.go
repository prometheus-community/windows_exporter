// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/ole"
	"github.com/prometheus-community/windows_exporter/internal/ole/wuapi"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestCloseWaitsForWorker(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stopsIn  time.Duration
		timedOut bool
	}{
		{name: "worker stops in time", stopsIn: 200 * time.Millisecond},
		{name: "search outlives the close bound", stopsIn: closeTimeout + time.Second, timedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})

			// The fake worker models a search that returns stopsIn after the cancellation.
			go func() {
				defer close(done)

				<-ctx.Done()
				time.Sleep(tc.stopsIn)
			}()

			var logs bytes.Buffer

			c := &Collector{
				logger:      slog.New(slog.NewTextHandler(&logs, nil)),
				ctxCancelFn: cancel,
				workerDone:  done,
			}
			start := time.Now()

			require.NoError(t, c.Close())

			if tc.timedOut {
				require.Less(t, time.Since(start), closeTimeout+time.Second/2, "Close is bounded")
				require.Contains(t, logs.String(), "Windows Update search still running at close")
				<-done
			} else {
				require.GreaterOrEqual(t, time.Since(start), tc.stopsIn, "Close waits for the worker")
				require.Empty(t, logs.String())
			}

			require.NoError(t, c.Close(), "Close is idempotent")
		})
	}
}

// TestBuildStopsPreviousWorker checks that a second Build stops the worker of
// the first one instead of leaking it.
func TestBuildStopsPreviousWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		defer close(done)

		<-ctx.Done()
	}()

	c := New(nil)
	c.logger = slog.New(slog.DiscardHandler)
	c.ctxCancelFn = cancel
	c.workerDone = done

	err := c.Build(slog.New(slog.DiscardHandler), nil)

	t.Cleanup(func() { _ = c.Close() })

	select {
	case <-done:
	default:
		t.Fatal("Build did not stop the worker of the previous Build")
	}

	if err != nil {
		// The Windows Update API may be unavailable on this host; the old
		// worker must be stopped either way.
		t.Logf("Build: %v", err)
	}
}

func TestFetchUpdatesPartialCollection(t *testing.T) {
	for _, tc := range []struct {
		name       string
		countError bool
		resultCode wuapi.OperationResultCode
	}{
		{name: "skip unreadable and duplicate items", resultCode: wuapi.OperationResultSucceeded},
		{name: "succeeded with errors keeps results", resultCode: wuapi.OperationResultSucceededWithErrors},
		{name: "count failure", countError: true, resultCode: wuapi.OperationResultSucceeded},
		{name: "failed search", resultCode: wuapi.OperationResultFailed},
		{name: "aborted search", resultCode: wuapi.OperationResultAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer

			logger := slog.New(slog.NewTextHandler(&logs, nil))
			c := &Collector{
				logger:                     logger,
				pendingUpdate:              prometheus.NewDesc("test_pending", "", []string{"id", "revision", "category", "severity", "title", "deployment_action"}, nil),
				pendingUpdateLastPublished: prometheus.NewDesc("test_published", "", []string{"id", "revision"}, nil),
				pendingKBInfo:              prometheus.NewDesc("test_pending_kb", "", []string{"id", "revision", "kb"}, nil),
				queryDurationSeconds:       prometheus.NewDesc("test_duration", "", nil, nil),
				lastScrapeMetric:           prometheus.NewDesc("test_timestamp", "", nil, nil),
			}

			searcher, attempted, criteria := fakeUpdateSearch(tc.countError, tc.resultCode)

			metrics, err := c.fetchUpdates(logger, searcher, 0)
			if tc.resultCode == wuapi.OperationResultFailed || tc.resultCode == wuapi.OperationResultAborted {
				// A search that did not succeed must not publish an empty pending list.
				require.ErrorIs(t, err, errSearchFailed)
				require.ErrorContains(t, err, tc.resultCode.String())
				require.Nil(t, metrics)
				require.Empty(t, *attempted)

				return
			}

			if tc.countError {
				require.ErrorIs(t, err, ole.HRESULT(0x80070005))
				require.Nil(t, metrics)
				require.Empty(t, *attempted)

				return
			}

			require.NoError(t, err)
			require.Equal(t, searchCriteria, *criteria)
			require.Equal(t, []int32{0, 1, 2, 3}, *attempted)
			require.Len(t, metrics, 8, "two distinct readable updates retain info and publication metrics plus scrape metrics")

			ids := []string{}
			actions := []string{}
			kbEntries := []string{}

			for _, metric := range metrics {
				switch metric.Desc() {
				case c.pendingUpdate:
					var sample dto.Metric
					require.NoError(t, metric.Write(&sample))

					for _, label := range sample.GetLabel() {
						switch label.GetName() {
						case "id":
							ids = append(ids, label.GetValue())
						case "deployment_action":
							actions = append(actions, label.GetValue())
						}
					}
				case c.pendingKBInfo:
					var sample dto.Metric
					require.NoError(t, metric.Write(&sample))

					var id, revision, kb string

					for _, label := range sample.GetLabel() {
						switch label.GetName() {
						case "id":
							id = label.GetValue()
						case "revision":
							revision = label.GetValue()
						case "kb":
							kb = label.GetValue()
						}
					}

					kbEntries = append(kbEntries, fmt.Sprintf("%s/%s/%s", id, revision, kb))
				}
			}

			require.Equal(t, []string{"update-0", "update-2"}, ids)
			require.Equal(t, []string{"installation", "optional_installation"}, actions)
			require.Equal(t, []string{"update-0/1/KB5007651", "update-2/1/KB5007651"}, kbEntries)

			require.Contains(t, logs.String(), "failed to fetch Windows Update history item")
			require.Contains(t, logs.String(), "get collection item 1")

			if tc.resultCode == wuapi.OperationResultSucceededWithErrors {
				require.Contains(t, logs.String(), "succeeded with errors")
			}
		})
	}
}

func TestAppendAutomaticUpdatesResults(t *testing.T) {
	const (
		vtEmpty = 0
		vtNull  = 1
		vtI4    = 3
		vtDate  = 7
		// noDate stands for a VT_DATE of 1601-01-01.
		noDate = 0xffff
	)

	for _, tc := range []struct {
		name                    string
		searchType, installType uint16
		wantSearchMetric        bool
		wantLog                 string
	}{
		// LastSearchSuccessDate is 1970-01-02 UTC; Automatic Updates never installed an update.
		{name: "unknown date is omitted", searchType: vtDate, installType: vtEmpty, wantSearchMetric: true},
		{name: "null date is omitted", searchType: vtDate, installType: vtNull, wantSearchMetric: true},
		{name: "zero FILETIME is omitted", searchType: vtDate, installType: noDate, wantSearchMetric: true},
		{name: "unexpected type is skipped", searchType: vtI4, installType: vtEmpty, wantLog: "failed to get Automatic Updates last search success date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer

			logger := slog.New(slog.NewTextHandler(&logs, nil))
			c := &Collector{
				lastSearchSuccess:       prometheus.NewDesc("test_last_search", "", nil, nil),
				lastInstallationSuccess: prometheus.NewDesc("test_last_installation", "", nil, nil),
			}

			metrics := c.appendAutomaticUpdatesResults(logger, fakeAutomaticUpdates(tc.searchType, tc.installType), nil)

			if !tc.wantSearchMetric {
				require.Empty(t, metrics)
				require.Contains(t, logs.String(), tc.wantLog)

				return
			}

			require.Len(t, metrics, 1, "a date that is not known is omitted")
			require.Equal(t, c.lastSearchSuccess, metrics[0].Desc())

			var sample dto.Metric
			require.NoError(t, metrics[0].Write(&sample))
			require.InDelta(t, 86400, sample.GetGauge().GetValue(), 0)
			require.Empty(t, logs.String())
		})
	}
}

func TestHistoryCountError(t *testing.T) {
	t.Parallel()

	// The exporter only skips a collector whose error has no other cause.
	require.Equal(t, ErrUpdateServiceDisabled, historyCountError(ole.HRESULT(0x80070422)))
	require.ErrorIs(t, ErrUpdateServiceDisabled, errors.ErrUnsupported)

	err := historyCountError(ole.HRESULT(0x80070005))
	require.ErrorIs(t, err, ole.HRESULT(0x80070005))
	require.NotErrorIs(t, err, errors.ErrUnsupported)
}

// fakeAutomaticUpdates returns IAutomaticUpdates2 results whose success dates
// have the given VARIANT types. A VT_DATE or VT_I4 value is 1970-01-02 UTC.
// The type 0xffff returns a VT_DATE of 1601-01-01, like a host that never
// installed an update.
func fakeAutomaticUpdates(searchType, installType uint16) *wuapi.AutomaticUpdates {
	release := windows.NewCallback(func(uintptr) uintptr { return 0 })

	getter := func(vt uint16) uintptr {
		return windows.NewCallback(func(_ uintptr, out *ole.Variant) uintptr {
			out.Type = vt
			if vt == 0xffff {
				out.Type = 7
				out.Value = int64(math.Float64bits(-109205))

				return 0
			}

			if vt != 0 && vt != 1 {
				out.Value = int64(math.Float64bits(25570))
			}

			return 0
		})
	}

	var resultsMethods [9]uintptr

	resultsMethods[2] = release
	resultsMethods[7] = getter(searchType)
	resultsMethods[8] = getter(installType)
	results := &wuapi.AutomaticUpdatesResults{VTable: &resultsMethods[0]}

	var autoUpdatesMethods [15]uintptr

	autoUpdatesMethods[2] = release
	autoUpdatesMethods[14] = windows.NewCallback(func(_ uintptr, out **wuapi.AutomaticUpdatesResults) uintptr {
		*out = results

		return 0
	})

	return &wuapi.AutomaticUpdates{VTable: &autoUpdatesMethods[0]}
}

// fakeUpdateSearch implements only the native slots exercised by a scrape.
// Item 1 cannot be read; both surrounding items remain available. Item 0 is a
// regular update and item 2 an optional one. Item 3 repeats the identity of
// item 0. The search criteria are recorded.
func fakeUpdateSearch(countError bool, resultCode wuapi.OperationResultCode) (*wuapi.UpdateSearcher, *[]int32, *string) {
	release := windows.NewCallback(func(uintptr) uintptr { return 0 })
	attempted := []int32{}

	var criteria string

	var selected int32

	var categoryMethods [10]uintptr

	categoryMethods[2] = release
	categoryMethods[9] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = 0

		return 0
	})
	categories := &wuapi.CategoryCollection{VTable: &categoryMethods[0]}

	var identityMethods [9]uintptr

	identityMethods[2] = release
	identityMethods[7] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = 1

		return 0
	})
	identityMethods[8] = windows.NewCallback(func(_ uintptr, out **uint16) uintptr {
		return fakeBSTR(fmt.Sprintf("update-%d", selected%3), out)
	})
	identity := &wuapi.UpdateIdentity{VTable: &identityMethods[0]}

	var updateMethods [49]uintptr

	updateMethods[2] = release
	updateMethods[7] = windows.NewCallback(func(_ uintptr, out **uint16) uintptr {
		return fakeBSTR("readable update", out)
	})
	updateMethods[11] = windows.NewCallback(func(_ uintptr, out **wuapi.CategoryCollection) uintptr {
		*out = categories

		return 0
	})
	updateMethods[19] = windows.NewCallback(func(_ uintptr, out **wuapi.UpdateIdentity) uintptr {
		*out = identity

		return 0
	})
	updateMethods[30] = windows.NewCallback(func(_ uintptr, out *ole.DATE) uintptr {
		*out = 25569 // Unix epoch.

		return 0
	})
	updateMethods[34] = windows.NewCallback(func(_ uintptr, out **uint16) uintptr {
		return fakeBSTR("Critical", out)
	})
	updateMethods[48] = windows.NewCallback(func(_ uintptr, out *wuapi.DeploymentAction) uintptr {
		*out = wuapi.DeploymentActionInstallation
		if selected == 2 {
			*out = wuapi.DeploymentActionOptionalInstallation
		}

		return 0
	})

	var kbMethods [11]uintptr

	kbMethods[2] = release
	kbMethods[7] = windows.NewCallback(func(_ uintptr, _ uintptr, out **uint16) uintptr {
		return fakeBSTR("5007651", out)
	})
	kbMethods[10] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = 1

		return 0
	})
	kbArticles := &wuapi.StringCollection{VTable: &kbMethods[0]}

	updateMethods[46] = windows.NewCallback(func(_ uintptr, out **wuapi.StringCollection) uintptr {
		*out = kbArticles

		return 0
	})

	update := &wuapi.Update{VTable: &updateMethods[0]}

	var collectionMethods [11]uintptr

	collectionMethods[2] = release
	collectionMethods[7] = windows.NewCallback(func(_ uintptr, index uintptr, out **wuapi.Update) uintptr {
		selected = int32(index)

		attempted = append(attempted, selected)
		if selected == 1 {
			return 0x80070005
		}

		*out = update

		return 0
	})
	collectionMethods[10] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		if countError {
			return 0x80070005
		}

		*out = 4

		return 0
	})
	updates := &wuapi.UpdateCollection{VTable: &collectionMethods[0]}

	var resultMethods [10]uintptr

	resultMethods[2] = release
	resultMethods[7] = windows.NewCallback(func(_ uintptr, out *wuapi.OperationResultCode) uintptr {
		*out = resultCode

		return 0
	})
	resultMethods[9] = windows.NewCallback(func(_ uintptr, out **wuapi.UpdateCollection) uintptr {
		*out = updates

		return 0
	})
	result := &wuapi.SearchResult{VTable: &resultMethods[0]}

	var searcherMethods [20]uintptr

	searcherMethods[2] = release
	searcherMethods[19] = windows.NewCallback(func(_ uintptr, input *uint16, out **wuapi.SearchResult) uintptr {
		criteria = windows.UTF16PtrToString(input)
		*out = result

		return 0
	})

	return &wuapi.UpdateSearcher{VTable: &searcherMethods[0]}, &attempted, &criteria
}

func fakeBSTR(value string, out **uint16) uintptr {
	units := append(utf16.Encode([]rune(value)), 0)

	ptr, _, _ := windows.NewLazySystemDLL("oleaut32.dll").NewProc("SysAllocStringLen").Call(
		uintptr(unsafe.Pointer(&units[0])),
		uintptr(len(units)-1),
	)
	if ptr == 0 {
		return 0x8007000e
	}

	*out = (*uint16)(unsafe.Pointer(ptr))

	return 0
}

func TestGetKBArticleIDs(t *testing.T) {
	t.Run("normalizes, deduplicates, and skips invalid or unreadable items", func(t *testing.T) {
		update := fakeKBUpdate(false, false, []string{
			"5007651",
			"<error>",
			" kb5007652 ",
			"KB5007651",
			"",
			"KB",
			"KB 5007653",
		})

		ids, err := getKBArticleIDs(update)
		require.NoError(t, err)
		require.Equal(t, []string{"KB5007651", "KB5007652", "KB5007653"}, ids)
	})

	t.Run("getter error", func(t *testing.T) {
		ids, err := getKBArticleIDs(fakeKBUpdate(true, false, nil))
		require.ErrorIs(t, err, ole.HRESULT(0x80070005))
		require.Nil(t, ids)
	})

	t.Run("count error", func(t *testing.T) {
		ids, err := getKBArticleIDs(fakeKBUpdate(false, true, nil))
		require.ErrorIs(t, err, ole.HRESULT(0x80070005))
		require.Nil(t, ids)
	})
}

func fakeKBUpdate(getterErr, countErr bool, items []string) *wuapi.Update {
	release := windows.NewCallback(func(uintptr) uintptr { return 0 })

	var kbMethods [11]uintptr

	kbMethods[2] = release
	kbMethods[7] = windows.NewCallback(func(_ uintptr, index uintptr, out **uint16) uintptr {
		i := int(index)
		if items[i] == "<error>" {
			return 0x80070005
		}

		return fakeBSTR(items[i], out)
	})
	kbMethods[10] = windows.NewCallback(func(_ uintptr, out *int32) uintptr {
		if countErr {
			return 0x80070005
		}

		*out = int32(len(items))

		return 0
	})
	kbCollection := &wuapi.StringCollection{VTable: &kbMethods[0]}

	var updateMethods [47]uintptr

	updateMethods[2] = release
	updateMethods[46] = windows.NewCallback(func(_ uintptr, out **wuapi.StringCollection) uintptr {
		if getterErr {
			return 0x80070005
		}

		*out = kbCollection

		return 0
	})

	return &wuapi.Update{VTable: &updateMethods[0]}
}
