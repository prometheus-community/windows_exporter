// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"golang.org/x/sys/windows"
)

const (
	// maxInfoWorkers bounds the goroutines that open processes for new cache entries.
	maxInfoWorkers = 8
	// ownerRetryInterval is how long a failed owner lookup is reused before the SID is looked up again.
	ownerRetryInterval = time.Minute
)

var (
	// errProcessGone reports that the PID no longer belongs to the snapshot process.
	errProcessGone = errors.New("process exited")
	// errOwnerUnresolved reports that the owner SID could not be resolved to an account name for now.
	// The SID is used as the owner until a later scrape resolves it.
	errOwnerUnresolved = errors.New("process owner not resolved")
)

// ownerLookup is a lookupCache entry.
type ownerLookup struct {
	owner string
	err   error
	// retryAt is when a failed lookup expires.
	retryAt time.Time
}

// processInfo holds the values of windows_process_info that are fixed for the lifetime of a process.
type processInfo struct {
	// createTime identifies the process together with the PID, because Windows reuses PIDs.
	createTime int64

	cmdLine        string
	owner          string
	processGroupID uint32
}

// resolveProcessInfo returns the info of each process, in the order of processes.
// Cached entries are reused while the PID and creation time match. The others are
// looked up in parallel. The cache keeps only the processes passed in.
func (c *Collector) resolveProcessInfo(processes []*processSnapshot) []processInfo {
	infos := make([]processInfo, len(processes))
	cached := make([]bool, len(processes))
	misses := make([]int, 0)

	for i, process := range processes {
		if info, ok := c.infoCache[process.pid]; ok && info.createTime == process.createTime {
			infos[i] = info
			cached[i] = true

			continue
		}

		misses = append(misses, i)
	}

	if len(misses) > 0 {
		var next atomic.Int64

		wg := sync.WaitGroup{}

		for range min(len(misses), runtime.GOMAXPROCS(0), maxInfoWorkers) {
			wg.Go(func() {
				for {
					n := int(next.Add(1)) - 1
					if n >= len(misses) {
						return
					}

					i := misses[n]
					c.lookupProcessInfo(processes[i], &infos[i], &cached[i])
				}
			})
		}

		wg.Wait()
	}

	c.expireOwnerLookups(time.Now())

	cache := make(map[uint32]processInfo, len(processes))

	for i, process := range processes {
		if cached[i] {
			cache[process.pid] = infos[i]
		}
	}

	c.infoCache = cache

	return infos
}

// expireOwnerLookups removes the resolved owners and the failed lookups that are due for a retry.
// Resolved owners of known processes are kept by infoCache, so lookupCache only holds the
// failed lookups between scrapes.
func (c *Collector) expireOwnerLookups(now time.Time) {
	c.lookupCache.Range(func(sid, value any) bool {
		lookup := value.(ownerLookup) //nolint:forcetypeassert // The cache only holds ownerLookup values.
		if lookup.err == nil || !now.Before(lookup.retryAt) {
			c.lookupCache.Delete(sid)
		}

		return true
	})
}

// lookupProcessInfo opens the process and reads its owner, command line and process group ID.
// cacheable is set only if the lookup succeeded. A panic leaves both values unset.
func (c *Collector) lookupProcessInfo(process *processSnapshot, info *processInfo, cacheable *bool) {
	defer func() {
		if r := recover(); r != nil {
			c.logger.LogAttrs(context.Background(), slog.LevelError, "Panic while reading process information",
				slog.Uint64("pid", uint64(process.pid)),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())),
			)
		}
	}()

	cmdLine, owner, processGroupID, err := c.getProcessInformation(process.pid, process.createTime)
	if err != nil {
		// Unresolved owners are logged once per lookup by getProcessOwner.
		if !errors.Is(err, errProcessGone) && !errors.Is(err, errOwnerUnresolved) {
			c.logger.LogAttrs(context.Background(), slog.LevelDebug, "Failed to get process information",
				slog.Uint64("pid", uint64(process.pid)),
				slog.String("process", process.name),
				slog.Any("err", err),
			)
		}
	}

	*info = processInfo{
		createTime:     process.createTime,
		cmdLine:        cmdLine,
		owner:          owner,
		processGroupID: processGroupID,
	}
	*cacheable = err == nil
}

// getProcessInformation returns the command line, owner and process group ID of a process.
// createTime is checked after opening the process, so a reused PID is not attributed to the old process.
// If the owner SID can't be resolved yet, the values are returned together with errOwnerUnresolved.
//
// ref: https://github.com/microsoft/hcsshim/blob/8beabacfc2d21767a07c20f8dd5f9f3932dbf305/internal/uvm/stats.go#L25
func (c *Collector) getProcessInformation(pid uint32, createTime int64) (string, string, uint32, error) {
	if pid == 0 {
		return "", "", 0, nil
	}

	hProcess, vmReadAccess, err := c.openProcess(pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return "", "", 0, nil
		}

		return "", "", 0, err
	}

	defer func(hProcess windows.Handle) {
		if err := windows.CloseHandle(hProcess); err != nil {
			c.logger.Warn("CloseHandle failed",
				slog.Any("err", err),
			)
		}
	}(hProcess)

	var creationTime, exitTime, kernelTime, userTime windows.Filetime

	if err := windows.GetProcessTimes(hProcess, &creationTime, &exitTime, &kernelTime, &userTime); err == nil &&
		createTime != 0 && int64(creationTime.HighDateTime)<<32|int64(creationTime.LowDateTime) != createTime {
		return "", "", 0, errProcessGone
	}

	// An unresolved owner is still returned, but the error keeps the info from being cached.
	owner, ownerErr := c.getProcessOwner(c.logger, hProcess)
	if ownerErr != nil && !errors.Is(ownerErr, errOwnerUnresolved) {
		return "", "", 0, ownerErr
	}

	var (
		cmdLine        string
		processGroupID uint32
	)

	if vmReadAccess {
		cmdLine, processGroupID, err = c.getExtendedProcessInformation(hProcess)
		if err != nil {
			return "", owner, processGroupID, err
		}
	}

	return cmdLine, owner, processGroupID, ownerErr
}

// processBasicInformation mirrors PROCESS_BASIC_INFORMATION with PebBaseAddress as an integer.
type processBasicInformation struct {
	ExitStatus                   uint32
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 int32
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

// getExtendedProcessInformation reads the command line and process group ID from the memory of a process.
//
// The addresses found there belong to the other process, so they are kept as integers and never stored in
// pointer types.
func (c *Collector) getExtendedProcessInformation(hProcess windows.Handle) (string, uint32, error) {
	// Get the process environment block (PEB) address
	var pbi processBasicInformation

	retLen := uint32(unsafe.Sizeof(pbi))
	if err := windows.NtQueryInformationProcess(hProcess, windows.ProcessBasicInformation, unsafe.Pointer(&pbi), retLen, &retLen); err != nil {
		return "", 0, fmt.Errorf("failed to query process basic information: %w", err)
	}

	// Minimal processes like Registry and Memory Compression have no PEB.
	if pbi.PebBaseAddress == 0 {
		return "", 0, nil
	}

	var processParameters uintptr

	err := readProcessMemory(hProcess, pbi.PebBaseAddress+unsafe.Offsetof(windows.PEB{}.ProcessParameters), &processParameters)
	if err != nil {
		return "", 0, err
	}

	if processParameters == 0 {
		return "", 0, nil
	}

	var processGroupID uint32

	err = readProcessMemory(hProcess, processParameters+unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.ProcessGroupId), &processGroupID)
	if err != nil {
		return "", 0, err
	}

	if !c.config.EnableCMDLine {
		return "", processGroupID, nil
	}

	var commandLine unicodeStringHeader

	err = readProcessMemory(hProcess, processParameters+unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.CommandLine), &commandLine)
	if err != nil {
		return "", processGroupID, err
	}

	// Length is in bytes.
	if commandLine.Length < 2 || commandLine.Buffer == 0 {
		return "", processGroupID, nil
	}

	cmdLineUTF16 := make([]uint16, commandLine.Length/2)

	err = windows.ReadProcessMemory(hProcess, commandLine.Buffer, (*byte)(unsafe.Pointer(&cmdLineUTF16[0])), uintptr(len(cmdLineUTF16)*2), nil)
	if err != nil {
		return "", processGroupID, fmt.Errorf("failed to read process memory: %w", err)
	}

	return strings.TrimSpace(win32.UTF16ToString(cmdLineUTF16)), processGroupID, nil
}

// readProcessMemory reads a value from the memory of another process. The constraint allows only
// types without pointers, see getExtendedProcessInformation.
func readProcessMemory[T uint32 | uintptr | unicodeStringHeader](hProcess windows.Handle, address uintptr, value *T) error {
	if err := windows.ReadProcessMemory(hProcess, address, (*byte)(unsafe.Pointer(value)), unsafe.Sizeof(*value), nil); err != nil {
		return fmt.Errorf("failed to read process memory: %w", err)
	}

	return nil
}

func (c *Collector) getProcessOwner(logger *slog.Logger, hProcess windows.Handle) (string, error) {
	var tok windows.Token

	if err := windows.OpenProcessToken(hProcess, windows.TOKEN_QUERY, &tok); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return "", nil
		}

		return "", fmt.Errorf("failed to open process token: %w", err)
	}

	defer func(tok windows.Token) {
		if err := tok.Close(); err != nil {
			logger.Warn("Token close failed",
				slog.Any("err", err),
			)
		}
	}(tok)

	tokenUser, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("failed to get token user: %w", err)
	}

	sid := tokenUser.User.Sid.String()

	now := time.Now()

	if cached, ok := c.lookupCache.Load(sid); ok {
		lookup := cached.(ownerLookup) //nolint:forcetypeassert // The cache only holds ownerLookup values.
		if lookup.err == nil || now.Before(lookup.retryAt) {
			return lookup.owner, lookup.err
		}
	}

	lookup := ownerLookup{owner: sid}

	account, domain, _, err := tokenUser.User.Sid.LookupAccount("")
	if err == nil {
		lookup.owner = win32.ValidString(fmt.Sprintf(`%s\%s`, domain, account))
	} else {
		// ERROR_NONE_MAPPED is returned for deleted accounts, but also if a network time-out prevents
		// the lookup, so no error is final. The SID is the owner until a retry resolves it.
		lookup.err = fmt.Errorf("%w: %w", errOwnerUnresolved, err)
		lookup.retryAt = now.Add(ownerRetryInterval)

		logger.LogAttrs(context.Background(), slog.LevelDebug, "Failed to resolve process owner",
			slog.String("sid", sid),
			slog.Any("err", err),
		)
	}

	c.lookupCache.Store(sid, lookup)

	return lookup.owner, lookup.err
}

func (c *Collector) openProcess(pid uint32) (windows.Handle, bool, error) {
	// Open the process with QUERY_INFORMATION and VM_READ permissions.
	hProcess, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err == nil {
		return hProcess, true, nil
	}

	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // The PID does not exist anymore.
		return 0, false, errProcessGone
	}

	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return 0, false, fmt.Errorf("failed to open process: %w", err)
	}

	hProcess, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return 0, false, errProcessGone
		}

		return 0, false, fmt.Errorf("failed to open process with limited permissions: %w", err)
	}

	return hProcess, false, nil
}
