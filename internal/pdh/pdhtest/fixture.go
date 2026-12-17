// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdhtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// Data holds counter samples recorded from pdh.dll, see [Recorder].
type Data struct {
	Objects []Object `json:"objects"`
}

// Object holds the counters of one performance object.
type Object struct {
	// Name is the English object name that the collector passed.
	Name     string    `json:"name"`
	Counters []Counter `json:"counters"`
}

// Counter holds the samples of one counter path.
type Counter struct {
	// Name is the English counter name that the collector passed.
	Name string `json:"name"`
	// Instance is the instance that the collector passed: "*" for all
	// instances, pdh.InstanceEmpty for an object without instances, or an
	// instance name.
	Instance string `json:"instance"`
	// Type is the PERF_* counter type that PdhGetCounterInfoW reported.
	Type uint32 `json:"type"`
	// TimeBase is the frequency that PdhGetCounterTimeBase reported, or 0.
	TimeBase int64 `json:"timeBase,omitempty"`
	// Raw holds the PdhGetRawCounterArrayW items of each sample. A nil sample
	// returns PDH_NO_DATA.
	Raw [][]Item `json:"raw,omitempty"`
	// Formatted holds the PdhGetFormattedCounterArrayW items of each sample,
	// with the value in [Item.Value].
	Formatted [][]Item `json:"formatted,omitempty"`
}

// Item is one instance in a counter array.
type Item struct {
	Name string `json:"name"`
	// Status is the PDH_CSTATUS_* of the value; 0 is PDH_CSTATUS_VALID_DATA.
	Status     uint32  `json:"status,omitempty"`
	First      int64   `json:"first,omitempty"`
	Second     int64   `json:"second,omitempty"`
	MultiCount uint32  `json:"multiCount,omitempty"`
	Value      float64 `json:"value,omitempty"`
}

// ReadFile reads data written by [Data.WriteFile].
func ReadFile(path string) (*Data, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to read PDH fixture %s: %w", path, err)
	}

	return &data, nil
}

// WriteFile writes the data as JSON with one item per line, sorted by object,
// counter and instance, so a fixture that is recorded again gives a readable
// diff.
func (d *Data) WriteFile(path string) error {
	var buf bytes.Buffer

	d.sort()

	buf.WriteString("{\n  \"objects\": [")

	for i, object := range d.Objects {
		writeSeparator(&buf, i)
		buf.WriteString("\n    {\n      \"name\": ")
		writeJSON(&buf, object.Name)
		buf.WriteString(",\n      \"counters\": [")

		for j, counter := range object.Counters {
			writeSeparator(&buf, j)
			buf.WriteString("\n        {\n          \"name\": ")
			writeJSON(&buf, counter.Name)
			buf.WriteString(",\n          \"instance\": ")
			writeJSON(&buf, counter.Instance)
			fmt.Fprintf(&buf, ",\n          \"type\": %d", counter.Type)

			if counter.TimeBase != 0 {
				fmt.Fprintf(&buf, ",\n          \"timeBase\": %d", counter.TimeBase)
			}

			writeSamples(&buf, "raw", counter.Raw)
			writeSamples(&buf, "formatted", counter.Formatted)
			buf.WriteString("\n        }")
		}

		buf.WriteString("\n      ]\n    }")
	}

	buf.WriteString("\n  ]\n}\n")

	return os.WriteFile(path, buf.Bytes(), 0o600)
}

func writeSamples(buf *bytes.Buffer, name string, samples [][]Item) {
	if len(samples) == 0 {
		return
	}

	fmt.Fprintf(buf, ",\n          %q: [", name)

	for i, sample := range samples {
		writeSeparator(buf, i)

		if sample == nil {
			buf.WriteString("\n            null")

			continue
		}

		buf.WriteString("\n            [")

		for j, item := range sample {
			writeSeparator(buf, j)
			buf.WriteString("\n              ")
			writeJSON(buf, item)
		}

		buf.WriteString("\n            ]")
	}

	buf.WriteString("\n          ]")
}

func writeSeparator(buf *bytes.Buffer, i int) {
	if i > 0 {
		buf.WriteByte(',')
	}
}

func writeJSON(buf *bytes.Buffer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		// Strings, numbers and Item always marshal.
		panic(err)
	}

	buf.Write(b)
}

// sort orders objects and counters; items keep the order PDH reported, which
// decides the occurrence of duplicate instance names.
func (d *Data) sort() {
	slices.SortFunc(d.Objects, func(a, b Object) int {
		return strings.Compare(a.Name, b.Name)
	})

	for _, object := range d.Objects {
		slices.SortFunc(object.Counters, func(a, b Counter) int {
			if c := strings.Compare(a.Name, b.Name); c != 0 {
				return c
			}

			return strings.Compare(a.Instance, b.Instance)
		})
	}
}

// counterKey identifies a counter path. Names are compared case-insensitively, like PDH does.
type counterKey struct {
	object, instance, counter string
}

func newCounterKey(object, instance, counter string) counterKey {
	return counterKey{
		object:   strings.ToLower(object),
		instance: strings.ToLower(instance),
		counter:  strings.ToLower(counter),
	}
}
