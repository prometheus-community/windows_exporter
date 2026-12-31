// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

// Package wuapi provides the Windows Update COM interfaces needed for update searches and metadata.
package wuapi

import (
	"errors"
	"iter"
	"strconv"

	"github.com/prometheus-community/windows_exporter/internal/ole"
	"golang.org/x/sys/windows"
)

// Native method slots from wuapi.h / [MS-UAMG] (slot = opnum - 1),
// including inherited IUnknown and IDispatch methods.
// https://learn.microsoft.com/en-us/windows/win32/api/wuapi/
const (
	updateSessionPutApplicationID = 8
	updateSessionCreateSearcher   = 12
	updateSessionPutLocale        = 16 // IUpdateSession2

	updateSearcherQueryHistory = 18
	updateSearcherSearch       = 19
	updateSearcherPutOnline    = 21
	updateSearcherHistoryCount = 22

	searchResultResultCode = 7
	searchResultUpdates    = 9

	automaticUpdatesResults   = 14 // IAutomaticUpdates2
	resultsLastSearchSuccess  = 7
	resultsLastInstallSuccess = 8

	// ISystemInformation: OemHardwareSupportLink is slot 7, RebootRequired is slot 8.
	systemInfoRebootRequired = 8

	updateCollectionItem  = 7
	updateCollectionCount = 10

	updateTitle            = 7
	updateCategories       = 11
	updateIdentity         = 19
	updateDeploymentTime   = 30
	updateSeverity         = 34
	updateKBArticleIDs     = 46
	updateDeploymentAction = 48

	// IWindowsDriverUpdate (inherits IUpdate; must QueryInterface first).
	driverUpdateClass        = 52
	driverUpdateHardwareID   = 53
	driverUpdateManufacturer = 54
	driverUpdateModel        = 55
	driverUpdateProvider     = 56

	identityRevision = 7
	identityUpdateID = 8

	categoryCollectionItem  = 7
	categoryCollectionCount = 9
	categoryName            = 7
	categoryOrder           = 12

	// IStringCollection has put_Item at slot 8, so get_Count is slot 10.
	stringCollectionItem  = 7
	stringCollectionCount = 10

	historyCollectionItem      = 7
	historyCollectionCount     = 9
	historyEntryOperation      = 7
	historyEntryResultCode     = 8
	historyEntryDate           = 10
	historyEntryUpdateIdentity = 11
	historyEntryTitle          = 12
	historyEntryClientAppID    = 15
)

var errNoInterface = ole.HRESULT(0x80004002)

type (
	UpdateSession       struct{ ole.Object } // IUpdateSession2
	UpdateSearcher      struct{ ole.Object }
	SearchResult        struct{ ole.Object }
	Update              struct{ ole.Object }
	WindowsDriverUpdate struct{ ole.Object } // IWindowsDriverUpdate
	UpdateIdentity      struct{ ole.Object }
	Category            struct{ ole.Object }

	AutomaticUpdates        struct{ ole.Object } // IAutomaticUpdates2
	AutomaticUpdatesResults struct{ ole.Object }
	SystemInformation       struct{ ole.Object } // ISystemInformation
	UpdateHistoryEntry      struct{ ole.Object } // IUpdateHistoryEntry
)

func NewUpdateSession() (*UpdateSession, error) {
	return ole.Create[UpdateSession](
		windows.GUID{Data1: 0x4cb43d7f, Data2: 0x7eee, Data3: 0x4906, Data4: [8]byte{0x86, 0x98, 0x60, 0xda, 0x1c, 0x38, 0xf2, 0xfe}},
		windows.GUID{Data1: 0x91caf7b0, Data2: 0xeb23, Data3: 0x49ed, Data4: [8]byte{0x99, 0x37, 0xc5, 0x2d, 0x81, 0x7f, 0x46, 0xf7}},
	)
}

func NewSystemInformation() (*SystemInformation, error) {
	return ole.Create[SystemInformation](
		windows.GUID{Data1: 0xc01b9ba0, Data2: 0xbea7, Data3: 0x41ba, Data4: [8]byte{0xb6, 0x04, 0xd0, 0xa3, 0x6f, 0x46, 0x91, 0x33}},
		windows.GUID{Data1: 0xade87bf7, Data2: 0x7b56, Data3: 0x4275, Data4: [8]byte{0x8f, 0xab, 0xb9, 0xb0, 0xe5, 0x91, 0x84, 0x4b}},
	)
}

func (s *SystemInformation) RebootRequired() (bool, error) {
	val, err := s.Get[int16](systemInfoRebootRequired)
	if err != nil {
		return false, err
	}

	return val != 0, nil
}

func (s *UpdateSession) SetUserLocale(locale uint32) error {
	return s.Put(updateSessionPutLocale, uintptr(locale))
}

func (s *UpdateSession) SetClientApplicationID(id string) error {
	return s.PutString(updateSessionPutApplicationID, id)
}

func (s *UpdateSession) CreateUpdateSearcher() (*UpdateSearcher, error) {
	return s.GetObject[UpdateSearcher](updateSessionCreateSearcher)
}

func (s *UpdateSearcher) SetOnline(online bool) error {
	var value uintptr
	// VARIANT_TRUE is a signed 16-bit -1.
	if online {
		value = 0xffff
	}

	return s.Put(updateSearcherPutOnline, value)
}

func (s *UpdateSearcher) GetTotalHistoryCount() (int32, error) {
	return s.Get[int32](updateSearcherHistoryCount)
}

func (s *UpdateSearcher) Search(criteria string) (*SearchResult, error) {
	return s.GetObjectStringArg[SearchResult](updateSearcherSearch, criteria)
}

func (s *UpdateSearcher) QueryHistory(startIndex, count int32) (*UpdateHistoryEntryCollection, error) {
	return s.GetObjectTwoArgs[UpdateHistoryEntryCollection](updateSearcherQueryHistory, uintptr(startIndex), uintptr(count))
}

// OperationResultCode is the WUA OperationResultCode enumeration.
// https://learn.microsoft.com/en-us/windows/win32/api/wuapi/ne-wuapi-operationresultcode
type OperationResultCode int32

const (
	OperationResultNotStarted          OperationResultCode = 0
	OperationResultInProgress          OperationResultCode = 1
	OperationResultSucceeded           OperationResultCode = 2
	OperationResultSucceededWithErrors OperationResultCode = 3
	OperationResultFailed              OperationResultCode = 4
	OperationResultAborted             OperationResultCode = 5
)

func (c OperationResultCode) String() string {
	switch c {
	case OperationResultNotStarted:
		return "not started"
	case OperationResultInProgress:
		return "in progress"
	case OperationResultSucceeded:
		return "succeeded"
	case OperationResultSucceededWithErrors:
		return "succeeded with errors"
	case OperationResultFailed:
		return "failed"
	case OperationResultAborted:
		return "aborted"
	default:
		return "unknown result code " + strconv.Itoa(int(c))
	}
}

// ResultCode is the overall result of the search. Search can succeed with a
// result that failed or is incomplete ([MS-UAMG] 2.2.9).
func (s *SearchResult) ResultCode() (OperationResultCode, error) {
	return s.Get[OperationResultCode](searchResultResultCode)
}

func (s *SearchResult) Updates() (*UpdateCollection, error) {
	return s.GetObject[UpdateCollection](searchResultUpdates)
}

// NewAutomaticUpdates creates the Microsoft.Update.AutoUpdate object.
func NewAutomaticUpdates() (*AutomaticUpdates, error) {
	return ole.Create[AutomaticUpdates](
		windows.GUID{Data1: 0xbfe18e9c, Data2: 0x6d87, Data3: 0x4450, Data4: [8]byte{0xb3, 0x7c, 0xe0, 0x2f, 0x0b, 0x37, 0x38, 0x03}},
		windows.GUID{Data1: 0x4a2f5c31, Data2: 0xcfd9, Data3: 0x410e, Data4: [8]byte{0xb7, 0xfb, 0x29, 0xa6, 0x53, 0x97, 0x3a, 0x0f}},
	)
}

func (a *AutomaticUpdates) Results() (*AutomaticUpdatesResults, error) {
	return a.GetObject[AutomaticUpdatesResults](automaticUpdatesResults)
}

func (r *AutomaticUpdatesResults) LastSearchSuccessDate() (ole.DATE, bool, error) {
	return r.GetDate(resultsLastSearchSuccess)
}

func (r *AutomaticUpdatesResults) LastInstallationSuccessDate() (ole.DATE, bool, error) {
	return r.GetDate(resultsLastInstallSuccess)
}

func (u *Update) Title() (string, error)        { return u.String(updateTitle) }
func (u *Update) MsrcSeverity() (string, error) { return u.String(updateSeverity) }
func (u *Update) Categories() (*CategoryCollection, error) {
	return u.GetObject[CategoryCollection](updateCategories)
}

func (u *Update) Identity() (*UpdateIdentity, error) {
	return u.GetObject[UpdateIdentity](updateIdentity)
}

func (u *Update) KBArticleIDs() (*StringCollection, error) {
	return u.GetObject[StringCollection](updateKBArticleIDs)
}

func (u *Update) LastDeploymentChangeTime() (ole.DATE, error) {
	return u.Get[ole.DATE](updateDeploymentTime)
}

// AsDriverUpdate queries IWindowsDriverUpdate on u. If supported, ok is true
// and the caller owns the returned reference and must call Release on it.
func (u *Update) AsDriverUpdate() (*WindowsDriverUpdate, bool, error) {
	driver, err := ole.QueryInterface[WindowsDriverUpdate](
		&u.Object,
		windows.GUID{Data1: 0xb383cd1a, Data2: 0x5ce9, Data3: 0x4504, Data4: [8]byte{0x9f, 0x63, 0x76, 0x4b, 0x12, 0x36, 0xf1, 0x91}},
	)
	if err != nil {
		if errors.Is(err, errNoInterface) {
			return nil, false, nil
		}

		return nil, false, err
	}

	return driver, true, nil
}

func (d *WindowsDriverUpdate) DriverClass() (string, error) { return d.String(driverUpdateClass) }
func (d *WindowsDriverUpdate) DriverHardwareID() (string, error) {
	return d.String(driverUpdateHardwareID)
}
func (d *WindowsDriverUpdate) DriverManufacturer() (string, error) {
	return d.String(driverUpdateManufacturer)
}
func (d *WindowsDriverUpdate) DriverModel() (string, error)    { return d.String(driverUpdateModel) }
func (d *WindowsDriverUpdate) DriverProvider() (string, error) { return d.String(driverUpdateProvider) }

// DeploymentAction is the WUA DeploymentAction enumeration.
// https://learn.microsoft.com/en-us/windows/win32/api/wuapi/ne-wuapi-deploymentaction
type DeploymentAction int32

const (
	DeploymentActionNone                 DeploymentAction = 0
	DeploymentActionInstallation         DeploymentAction = 1
	DeploymentActionUninstallation       DeploymentAction = 2
	DeploymentActionDetection            DeploymentAction = 3
	DeploymentActionOptionalInstallation DeploymentAction = 4
)

func (u *Update) DeploymentAction() (DeploymentAction, error) {
	return u.Get[DeploymentAction](updateDeploymentAction)
}

func (i *UpdateIdentity) UpdateID() (string, error)      { return i.String(identityUpdateID) }
func (i *UpdateIdentity) RevisionNumber() (int32, error) { return i.Get[int32](identityRevision) }
func (c *Category) Name() (string, error)                { return c.String(categoryName) }
func (c *Category) Order() (int32, error)                { return c.Get[int32](categoryOrder) }

func (h *UpdateHistoryEntry) Operation() (int32, error)  { return h.Get[int32](historyEntryOperation) }
func (h *UpdateHistoryEntry) ResultCode() (int32, error) { return h.Get[int32](historyEntryResultCode) }
func (h *UpdateHistoryEntry) Date() (ole.DATE, error)    { return h.Get[ole.DATE](historyEntryDate) }
func (h *UpdateHistoryEntry) Title() (string, error)     { return h.String(historyEntryTitle) }
func (h *UpdateHistoryEntry) ClientApplicationID() (string, error) {
	return h.String(historyEntryClientAppID)
}
func (h *UpdateHistoryEntry) UpdateIdentity() (*UpdateIdentity, error) {
	return h.GetObject[UpdateIdentity](historyEntryUpdateIdentity)
}

// UpdateCollection uses IUpdateCollection's native layout and zero-based indices.
type UpdateCollection struct{ ole.Object }

func (c *UpdateCollection) count() (int32, error) {
	return c.Get[int32](updateCollectionCount)
}

func (c *UpdateCollection) item(index int32) (*Update, error) {
	return c.GetObjectArg[Update](updateCollectionItem, uintptr(index))
}

func (c *UpdateCollection) All() iter.Seq2[*Update, error] {
	return ole.BorrowedItems(c.count, c.item, func(item *Update) { item.Release() })
}

// CategoryCollection uses ICategoryCollection's distinct native count slot.
type CategoryCollection struct{ ole.Object }

func (c *CategoryCollection) count() (int32, error) {
	return c.Get[int32](categoryCollectionCount)
}

func (c *CategoryCollection) item(index int32) (*Category, error) {
	return c.GetObjectArg[Category](categoryCollectionItem, uintptr(index))
}

func (c *CategoryCollection) All() iter.Seq2[*Category, error] {
	return ole.BorrowedItems(c.count, c.item, func(item *Category) { item.Release() })
}

// StringCollection uses IStringCollection's native layout.
type StringCollection struct{ ole.Object }

func (c *StringCollection) count() (int32, error) {
	return c.Get[int32](stringCollectionCount)
}

func (c *StringCollection) item(index int32) (string, error) {
	return c.StringArg(stringCollectionItem, uintptr(index))
}

func (c *StringCollection) All() iter.Seq2[string, error] {
	return ole.BorrowedItems(c.count, c.item, func(string) {})
}

// UpdateHistoryEntryCollection uses IUpdateHistoryEntryCollection's native layout.
type UpdateHistoryEntryCollection struct{ ole.Object }

func (c *UpdateHistoryEntryCollection) count() (int32, error) {
	return c.Get[int32](historyCollectionCount)
}

func (c *UpdateHistoryEntryCollection) item(index int32) (*UpdateHistoryEntry, error) {
	return c.GetObjectArg[UpdateHistoryEntry](historyCollectionItem, uintptr(index))
}

func (c *UpdateHistoryEntryCollection) All() iter.Seq2[*UpdateHistoryEntry, error] {
	return ole.BorrowedItems(c.count, c.item, func(item *UpdateHistoryEntry) { item.Release() })
}
