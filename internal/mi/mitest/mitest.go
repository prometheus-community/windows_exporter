// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package mitest records and replays the results of MI queries, so a test of
// a collector that reads WMI gets the same rows on every host. Most tests use
// it through the package testfixture.
//
// A recording holds the decoded rows, not the native instances: every element
// of the slice passed to [mi.Session.Query], encoded as JSON by its exported
// fields. A replayed error has the recorded MI result code, but not the text of
// the original error.
package mitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/prometheus-community/windows_exporter/internal/mi"
)

// ErrNoData is returned by a [Replay] for a query, or a repetition of it,
// that was not recorded.
var ErrNoData = errors.New("no recorded data")

// Data is the recorded MI data.
type Data struct {
	Queries []Query `json:"queries"`
}

// Query holds the results of a query in the order it was run.
type Query struct {
	Namespace string   `json:"namespace"`
	Query     string   `json:"query"`
	Results   []Result `json:"results"`
}

// Result is the result of one run.
type Result struct {
	// Error is the MI result code of a failed run, or 0.
	Error mi.ResultError `json:"error,omitempty"`
	// Rows are the rows the run returned. A failed run can have rows too.
	Rows []json.RawMessage `json:"rows"`
}

type queryKey struct {
	namespace, query string
}

// newQueryKey ignores case, as WMI does.
func newQueryKey(namespace, query string) queryKey {
	return queryKey{strings.ToLower(namespace), strings.ToLower(query)}
}

// Parse reads data written by [Data.AppendJSON].
func Parse(b []byte) (*Data, error) {
	var data Data

	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to parse MI data: %w", err)
	}

	seen := map[queryKey]bool{}

	for _, query := range data.Queries {
		key := newQueryKey(query.Namespace, query.Query)
		if seen[key] {
			return nil, fmt.Errorf("query %q in %s is recorded twice", query.Query, query.Namespace)
		}

		seen[key] = true
	}

	return &data, nil
}

// Recorder is a [mi.QueryHook] that runs the queries and records their rows.
type Recorder struct {
	mu      sync.Mutex
	queries map[queryKey]*Query
	err     error
}

var _ mi.QueryHook = (*Recorder)(nil)

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder {
	return &Recorder{queries: map[queryKey]*Query{}}
}

// Query implements [mi.QueryHook].
func (r *Recorder) Query(namespace, query string, dst any, run func() error) error {
	rows := reflect.ValueOf(dst).Elem()
	before := rows.Len()
	runErr := run()

	result := Result{Rows: []json.RawMessage{}}

	r.mu.Lock()
	defer r.mu.Unlock()

	if runErr != nil && !errors.As(runErr, &result.Error) {
		r.err = errors.Join(r.err, fmt.Errorf("query %q failed without an MI result: %w", query, runErr))
	}

	// A timeout says nothing about the data source, and a collector that only
	// logs it would leave an incomplete recording behind.
	if result.Error == mi.MI_RESULT_INVALID_OPERATION_TIMEOUT {
		r.err = errors.Join(r.err, fmt.Errorf("query %q timed out: %w", query, runErr))
	}

	for i := before; i < rows.Len(); i++ {
		row, err := marshal(rows.Index(i).Interface())
		if err != nil {
			r.err = errors.Join(r.err, fmt.Errorf("query %q returned a row that cannot be recorded: %w", query, err))

			break
		}

		result.Rows = append(result.Rows, row)
	}

	key := newQueryKey(namespace, query)

	recorded, ok := r.queries[key]
	if !ok {
		recorded = &Query{Namespace: namespace, Query: query}
		r.queries[key] = recorded
	}

	recorded.Results = append(recorded.Results, result)

	return runErr
}

// Data returns the recorded results, sorted by namespace and query. It fails
// if a result could not be recorded.
func (r *Recorder) Data() (*Data, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return nil, r.err
	}

	data := &Data{}

	for _, query := range r.queries {
		data.Queries = append(data.Queries, Query{
			Namespace: query.Namespace, Query: query.Query, Results: slices.Clone(query.Results),
		})
	}

	slices.SortFunc(data.Queries, func(a, b Query) int {
		if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}

		return strings.Compare(a.Query, b.Query)
	})

	return data, nil
}

// Replay is a [mi.QueryHook] that returns recorded rows. It never runs a
// query: one that was not recorded fails with [ErrNoData].
type Replay struct {
	mu      sync.Mutex
	queries map[queryKey][]Result
}

var _ mi.QueryHook = (*Replay)(nil)

// NewReplay returns a Replay of data.
func NewReplay(data *Data) *Replay {
	r := &Replay{queries: map[queryKey][]Result{}}

	for _, query := range data.Queries {
		r.queries[newQueryKey(query.Namespace, query.Query)] = query.Results
	}

	return r
}

// Query implements [mi.QueryHook].
func (r *Replay) Query(namespace, query string, dst any, _ func() error) error {
	key := newQueryKey(namespace, query)

	r.mu.Lock()

	results := r.queries[key]
	if len(results) == 0 {
		r.mu.Unlock()

		return fmt.Errorf("query %q in %s: %w", query, namespace, ErrNoData)
	}

	r.queries[key] = results[1:]
	r.mu.Unlock()

	rows := reflect.ValueOf(dst).Elem()

	for _, raw := range results[0].Rows {
		row := reflect.New(rows.Type().Elem())

		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()

		if err := decoder.Decode(row.Interface()); err != nil {
			return fmt.Errorf("failed to replay a row of query %q: %w", query, err)
		}

		rows.Set(reflect.Append(rows, row.Elem()))
	}

	if results[0].Error != mi.MI_RESULT_OK {
		return results[0].Error
	}

	return nil
}

// AppendJSON writes the data with one row per line, so a changed value is a
// small diff. indent is the indentation of the line that buf ends with.
func (d *Data) AppendJSON(buf *bytes.Buffer, indent string) error {
	nl := func(level int) {
		buf.WriteByte('\n')
		buf.WriteString(indent)
		buf.WriteString(strings.Repeat("    ", level))
	}

	buf.WriteString("{")
	nl(1)
	buf.WriteString(`"queries": [`)

	for i, query := range d.Queries {
		writeSeparator(buf, i)
		nl(2)
		buf.WriteString("{")

		for _, field := range [][2]string{{"namespace", query.Namespace}, {"query", query.Query}} {
			value, err := marshal(field[1])
			if err != nil {
				return err
			}

			nl(3)
			fmt.Fprintf(buf, "%q: %s,", field[0], value)
		}

		nl(3)
		buf.WriteString(`"results": [`)

		for j, result := range query.Results {
			writeSeparator(buf, j)
			nl(4)
			buf.WriteString("{")

			if result.Error != mi.MI_RESULT_OK {
				nl(5)
				fmt.Fprintf(buf, `"error": %d,`, uint64(result.Error))
			}

			nl(5)
			buf.WriteString(`"rows": [`)

			for k, row := range result.Rows {
				writeSeparator(buf, k)
				nl(6)
				buf.Write(row)
			}

			if len(result.Rows) > 0 {
				nl(5)
			}

			buf.WriteString("]")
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

	return nil
}

func writeSeparator(buf *bytes.Buffer, i int) {
	if i > 0 {
		buf.WriteByte(',')
	}
}

// marshal encodes v on one line and keeps <, > and &, which WQL uses.
func marshal(v any) (json.RawMessage, error) {
	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSpace(buf.Bytes()), nil
}
