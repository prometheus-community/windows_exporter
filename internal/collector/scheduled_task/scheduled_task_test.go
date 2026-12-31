// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package scheduled_task_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/scheduled_task"
	"github.com/prometheus-community/windows_exporter/internal/ole/oletest"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, scheduled_task.Name, scheduled_task.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, scheduled_task.New, nil)
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on a host with the tasks that AGENTS.md describes.
func TestCollectorFixture(t *testing.T) {
	// The collector reads the paths of all tasks and folders before it filters
	// them. Hide the ones of the host.
	hideOthers := oletest.ReplaceStrings(func(path string) string {
		if path == `\` || path == `\lab` || strings.HasPrefix(path, `\lab\`) {
			return path
		}

		return `\hidden`
	})

	testfixture.Run(t, "testdata", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, scheduled_task.New, &scheduled_task.Config{
			TaskInclude: utils.MustCompileAnchored("/lab/.+"),
			TaskExclude: utils.MustCompileAnchored("/lab/excluded/.+"),
			MissedRuns:  true,
		})
		tasks := slices.Sorted(maps.Keys(testutils.MetricValuesByLabel(families, "windows_scheduled_task_state", "task")))
		require.Equal(t, []string{"/lab/disabled", "/lab/failed", "/lab/never", "/lab/running", "/lab/sub/nested", "/lab/succeeded"}, tasks,
			"the host has not the tasks in AGENTS.md")
		testutils.RequireGolden(t, families)
	}, testfixture.OLE(hideOthers))
}
