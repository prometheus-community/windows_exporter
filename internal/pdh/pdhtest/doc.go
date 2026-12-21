// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

// Package pdhtest records the performance counter data that collectors read
// from pdh.dll and replays it. Tests use it through the testfixture package,
// which records and replays every data source of a collector in one file.
package pdhtest
