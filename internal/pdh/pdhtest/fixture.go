// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package pdhtest

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	// returns the status in RawStatus, or PDH_NO_DATA.
	Raw [][]Item `json:"raw,omitempty"`
	// RawStatus holds the error that PdhGetRawCounterArrayW returned for each
	// sample, 0 for success. It is omitted if every read succeeded.
	RawStatus []uint32 `json:"rawStatus,omitempty"`
	// Formatted holds the PdhGetFormattedCounterArrayW items of each sample,
	// with the value in [Item.Value].
	Formatted [][]Item `json:"formatted,omitempty"`
	// FormattedStatus is RawStatus for Formatted.
	FormattedStatus []uint32 `json:"formattedStatus,omitempty"`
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

// Parse decodes data written by [Data.AppendJSON]. Unknown fields are an
// error, so a typo in a hand-edited fixture is not ignored.
func Parse(b []byte) (*Data, error) {
	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to parse PDH data: %w", err)
	}

	return &data, nil
}

// AppendJSON writes the data as JSON with one item per line, sorted by
// object, counter and instance, so data that is recorded again gives a
// readable diff. Every line after the first starts with indent.
func (d *Data) AppendJSON(buf *bytes.Buffer, indent string) {
	d.sort()

	nl := func(level int) {
		buf.WriteByte('\n')
		buf.WriteString(indent)
		buf.WriteString(strings.Repeat("    ", level))
	}

	buf.WriteString("{")
	nl(1)
	buf.WriteString(`"objects": [`)

	for i, object := range d.Objects {
		writeSeparator(buf, i)
		nl(2)
		buf.WriteString("{")
		nl(3)
		buf.WriteString(`"name": `)
		writeJSON(buf, object.Name)
		buf.WriteString(",")
		nl(3)
		buf.WriteString(`"counters": [`)

		for j, counter := range object.Counters {
			writeSeparator(buf, j)
			nl(4)
			buf.WriteString("{")
			nl(5)
			buf.WriteString(`"name": `)
			writeJSON(buf, counter.Name)
			buf.WriteString(",")
			nl(5)
			buf.WriteString(`"instance": `)
			writeJSON(buf, counter.Instance)
			buf.WriteString(",")
			nl(5)
			fmt.Fprintf(buf, `"type": %d`, counter.Type)

			if counter.TimeBase != 0 {
				buf.WriteString(",")
				nl(5)
				fmt.Fprintf(buf, `"timeBase": %d`, counter.TimeBase)
			}

			writeSamples(buf, nl, "raw", counter.Raw)
			writeStatus(buf, nl, "rawStatus", counter.RawStatus)
			writeSamples(buf, nl, "formatted", counter.Formatted)
			writeStatus(buf, nl, "formattedStatus", counter.FormattedStatus)
			nl(4)
			buf.WriteString("}")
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
}

func writeSamples(buf *bytes.Buffer, nl func(level int), name string, samples [][]Item) {
	if len(samples) == 0 {
		return
	}

	buf.WriteString(",")
	nl(5)
	fmt.Fprintf(buf, "%q: [", name)

	for i, sample := range samples {
		writeSeparator(buf, i)
		nl(6)

		if sample == nil {
			buf.WriteString("null")

			continue
		}

		buf.WriteString("[")

		for j, item := range sample {
			writeSeparator(buf, j)
			nl(7)
			writeJSON(buf, item)
		}

		nl(6)
		buf.WriteString("]")
	}

	nl(5)
	buf.WriteString("]")
}

// writeStatus writes the statuses on one line, or nothing if every read
// succeeded.
func writeStatus(buf *bytes.Buffer, nl func(level int), name string, status []uint32) {
	if !slices.ContainsFunc(status, func(s uint32) bool { return s != 0 }) {
		return
	}

	buf.WriteString(",")
	nl(5)
	fmt.Fprintf(buf, "%q: ", name)
	writeJSON(buf, status)
}

func writeSeparator(buf *bytes.Buffer, i int) {
	if i > 0 {
		buf.WriteByte(',')
	}
}

func writeJSON(buf *bytes.Buffer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		// Strings and Item always marshal; the recorder drops NaN and Inf.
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
