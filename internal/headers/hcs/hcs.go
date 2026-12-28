// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package hcs

import (
	"encoding/json"
	"fmt"

	"github.com/prometheus-community/windows_exporter/internal/headers/apihook"
	"github.com/prometheus-community/windows_exporter/internal/utils"
	"golang.org/x/sys/windows"
)

//nolint:gochecknoglobals
var (
	ContainerQuery = utils.Must(windows.UTF16PtrFromString(`{"Types":["Container"]}`))
	// StatisticsQuery queries the statistics and the process list in one call.
	StatisticsQuery = utils.Must(windows.UTF16PtrFromString(`{"PropertyTypes":["Statistics","ProcessList"]}`))

	virtualMachineQuery = utils.Must(windows.UTF16PtrFromString(`{"Types":["VirtualMachine"]}`))
	memoryQuery         = utils.Must(windows.UTF16PtrFromString(`{"PropertyTypes":["Memory"]}`))
)

// GetContainers lists the containers that the Host Compute Service knows.
func GetContainers() ([]Properties, error) {
	return apihook.Call("hcs.GetContainers", getContainers)
}

func getContainers() ([]Properties, error) {
	operation, err := CreateOperation()
	if err != nil {
		return nil, fmt.Errorf("failed to create operation: %w", err)
	}

	defer CloseOperation(operation)

	if err := EnumerateComputeSystems(ContainerQuery, operation); err != nil {
		return nil, fmt.Errorf("failed to enumerate compute systems: %w", err)
	}

	resultDocument, err := WaitForOperationResult(operation, 1000)
	if err != nil {
		return nil, fmt.Errorf("failed to wait and get for operation result: %w - %s", err, resultDocument)
	} else if resultDocument == "" {
		return nil, ErrEmptyResultDocument
	}

	var computeSystems []Properties
	if err := json.Unmarshal([]byte(resultDocument), &computeSystems); err != nil {
		return nil, fmt.Errorf("failed to unmarshal compute systems: %w", err)
	}

	return computeSystems, nil
}

// GetContainerStatistics returns the statistics and the process list of a container.
// The Statistics field is never nil if no error is returned.
func GetContainerStatistics(containerID string) (Properties, error) {
	return apihook.CallArg("hcs.GetContainerStatistics", containerID, func() (Properties, error) { return getContainerStatistics(containerID) })
}

func getContainerStatistics(containerID string) (Properties, error) {
	computeSystem, err := OpenComputeSystem(containerID)
	if err != nil {
		return Properties{}, fmt.Errorf("failed to open compute system: %w", err)
	}

	defer CloseComputeSystem(computeSystem)

	operation, err := CreateOperation()
	if err != nil {
		return Properties{}, fmt.Errorf("failed to create operation: %w", err)
	}

	defer CloseOperation(operation)

	if err := GetComputeSystemProperties(computeSystem, operation, StatisticsQuery); err != nil {
		return Properties{}, fmt.Errorf("failed to enumerate compute systems: %w", err)
	}

	resultDocument, err := WaitForOperationResult(operation, 1000)
	if err != nil {
		return Properties{}, fmt.Errorf("failed to get compute system properties: %w", err)
	} else if resultDocument == "" {
		return Properties{}, ErrEmptyResultDocument
	}

	return parseStatistics(containerID, resultDocument)
}

func parseStatistics(containerID, resultDocument string) (Properties, error) {
	var properties Properties
	if err := json.Unmarshal([]byte(resultDocument), &properties); err != nil {
		return Properties{}, fmt.Errorf("failed to unmarshal system properties: %w", err)
	}

	if properties.Statistics == nil {
		return Properties{}, fmt.Errorf("no statistics found for container %s", containerID)
	}

	return properties, nil
}

// GetVirtualMachines lists the virtual machines that the Host Compute Service knows.
func GetVirtualMachines() ([]Properties, error) {
	return apihook.Call("hcs.GetVirtualMachines", getVirtualMachines)
}

func getVirtualMachines() ([]Properties, error) {
	operation, err := CreateOperation()
	if err != nil {
		return nil, fmt.Errorf("failed to create operation: %w", err)
	}
	defer CloseOperation(operation)

	if err := EnumerateComputeSystems(virtualMachineQuery, operation); err != nil {
		return nil, fmt.Errorf("failed to enumerate compute systems: %w", err)
	}

	resultDocument, err := WaitForOperationResult(operation, 1000)
	if err != nil {
		return nil, fmt.Errorf("failed to wait for operation result: %w - %s", err, resultDocument)
	} else if resultDocument == "" {
		return nil, ErrEmptyResultDocument
	}

	var computeSystems []Properties
	if err := json.Unmarshal([]byte(resultDocument), &computeSystems); err != nil {
		return nil, fmt.Errorf("failed to unmarshal compute systems: %w", err)
	}

	return computeSystems, nil
}

// GetMemoryProperties returns the JSON document with the "Memory" property of
// the compute system id. The document is never empty if no error is returned.
func GetMemoryProperties(id string) (string, error) {
	return apihook.CallArg("hcs.GetMemoryProperties", id, func() (string, error) { return getMemoryProperties(id) })
}

func getMemoryProperties(id string) (string, error) {
	computeSystem, err := OpenComputeSystem(id)
	if err != nil {
		return "", fmt.Errorf("failed to open compute system: %w", err)
	}

	defer CloseComputeSystem(computeSystem)

	operation, err := CreateOperation()
	if err != nil {
		return "", fmt.Errorf("failed to create operation: %w", err)
	}

	defer CloseOperation(operation)

	if err := GetComputeSystemProperties(computeSystem, operation, memoryQuery); err != nil {
		return "", fmt.Errorf("failed to get compute system properties: %w", err)
	}

	resultDocument, err := WaitForOperationResult(operation, 1000)
	if err != nil {
		return "", fmt.Errorf("failed to wait for operation result: %w", err)
	} else if resultDocument == "" {
		return "", ErrEmptyResultDocument
	}

	return resultDocument, nil
}
