// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package kernel32

import (
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"golang.org/x/sys/windows"
)

type JobObjectBasicAccountingInformation struct {
	TotalUserTime             uint64
	TotalKernelTime           uint64
	ThisPeriodTotalUserTime   uint64
	ThisPeriodTotalKernelTime uint64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// JobObjectBasicAndIOAccountingInformation is a structure that contains
// both basic accounting information and I/O accounting information
// for a job object. It is used with the QueryInformationJobObject function.
// The structure is defined in the Windows API documentation.
// https://learn.microsoft.com/en-us/windows/win32/api/winnt/ns-winnt-jobobject_basic_and_io_accounting_information
type JobObjectBasicAndIOAccountingInformation struct {
	BasicInfo JobObjectBasicAccountingInformation
	IoInfo    windows.IO_COUNTERS
}
type JobObjectMemoryUsageInformation struct {
	JobMemory         uint64
	PeakJobMemoryUsed uint64
}

// JobObjectBasicProcessIDList is the fixed-size head of JOBOBJECT_BASIC_PROCESS_ID_LIST.
// The ProcessIdList entries are ULONG_PTR and continue past the declared array;
// use QueryJobObjectProcessIDs to read them.
// https://learn.microsoft.com/en-us/windows/win32/api/winnt/ns-winnt-jobobject_basic_process_id_list
type JobObjectBasicProcessIDList struct {
	NumberOfAssignedProcesses uint32
	NumberOfProcessIdsInList  uint32
	ProcessIdList             [1]uintptr
}

// ProcessIDs returns all process IDs of a list that was read into a buffer of
// bufferSize bytes, which must hold at least the struct. The result shares the
// memory of the buffer.
func (l *JobObjectBasicProcessIDList) ProcessIDs(bufferSize int) ([]uintptr, error) {
	if err := win32.CheckBuffer(bufferSize, unsafe.Offsetof(l.ProcessIdList), unsafe.Sizeof(l.ProcessIdList[0]), l.NumberOfProcessIdsInList); err != nil {
		return nil, err
	}

	return unsafe.Slice(&l.ProcessIdList[0], l.NumberOfProcessIdsInList), nil
}

// VM_COUNTERS_EX2 is the ProcessVmCounters layout used by NtQueryInformationProcess.
// PrivateUsage is private commit; PrivateWorkingSetSize is resident private memory.
type VM_COUNTERS_EX2 struct {
	PeakVirtualSize            uintptr
	VirtualSize                uintptr
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
	PrivateWorkingSetSize      uintptr
	SharedCommitUsage          uintptr
}
