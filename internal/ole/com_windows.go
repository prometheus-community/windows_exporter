// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows && (amd64 || arm64)

package ole

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/lazyproc"
	"golang.org/x/sys/windows"
)

//nolint:gochecknoglobals
var (
	ole32             = windows.NewLazySystemDLL("ole32.dll")
	oleaut32          = windows.NewLazySystemDLL("oleaut32.dll")
	coInitializeEx    = ole32.NewProc("CoInitializeEx")
	coUninitialize    = ole32.NewProc("CoUninitialize")
	coCreateInstance  = ole32.NewProc("CoCreateInstance")
	sysAllocStringLen = oleaut32.NewProc("SysAllocStringLen")
	sysFreeString     = oleaut32.NewProc("SysFreeString")
	sysStringLen      = oleaut32.NewProc("SysStringLen")
	variantClear      = oleaut32.NewProc("VariantClear")

	loadOle32    = lazyproc.Once(ole32, coInitializeEx, coUninitialize, coCreateInstance)
	loadOleaut32 = lazyproc.Once(oleaut32, sysAllocStringLen, sysFreeString, sysStringLen, variantClear)
)

// Initialize initializes the MTA and disables legacy OLE 1.0 DDE. The caller
// must lock its OS thread before calling and release all objects before
// Uninitialize on that same thread. S_FALSE is successful initialization.
// A missing ole32 or oleaut32 export fails Initialize instead of panicking
// in a later call.
func Initialize() error {
	if err := errors.Join(loadOle32(), loadOleaut32()); err != nil {
		return fmt.Errorf("initialize COM: %w", err)
	}

	hr, _, _ := coInitializeEx.Call(0, windows.COINIT_MULTITHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err := ResultError(hr); err != nil {
		return fmt.Errorf("initialize COM: %w", err)
	}

	return nil
}

// Uninitialize balances a successful Initialize on the same locked OS thread.
// Release all owned COM interfaces before calling it.
func Uninitialize() {
	// CoUninitialize returns void; GetLastError is irrelevant.
	_, _, _ = coUninitialize.Call()
}

// Call invokes a native COM method and returns its primary result. COM methods
// report HRESULTs or reference counts directly; GetLastError is irrelevant.
// Convert pointers to uintptr in the call expression so uintptrescapes moves
// their storage to the heap, where reentrant Go callbacks cannot invalidate
// native pointers by growing and moving the goroutine stack.
//
//go:uintptrescapes
func Call(fn uintptr, args ...uintptr) uintptr {
	result, _, _ := syscall.SyscallN(fn, args...)

	return result
}

// Object is the common native COM interface layout. VTable points to the native
// function table and is owned by COM. Object must be the first field of every
// interface wrapper; never copy it or move it between apartments.
type Object struct{ VTable *uintptr }

// nativeScalar includes only output layouts used by these COM bindings. A Go
// bool is deliberately excluded: COM VARIANT_BOOL uses a signed 16-bit integer.
type nativeScalar interface {
	~int16 | ~int32 | ~uint32 | ~float64 | bstr
}

// nativeObject requires the common COM interface layout without extra Go data.
type nativeObject interface{ ~struct{ Object } }

// ErrNilObject reports a call on a nil interface pointer, an interface without
// a vtable, or an empty vtable slot. Dereferencing them would crash the process
// instead of failing the call.
var ErrNilObject = errors.New("COM interface or vtable slot is nil")

// Method returns the address of the zero-based native vtable slot. It returns
// ErrNilObject instead of dereferencing a nil interface, a nil vtable or
// calling an empty slot.
func (o *Object) Method(slot uintptr) (uintptr, error) {
	if o == nil || o.VTable == nil {
		return 0, ErrNilObject
	}

	fn := *(*uintptr)(unsafe.Add(unsafe.Pointer(o.VTable), slot*unsafe.Sizeof(uintptr(0))))
	if fn == 0 {
		return 0, fmt.Errorf("COM vtable slot %d: %w", slot, ErrNilObject)
	}

	return fn, nil
}

// Release relinquishes an owned interface reference. Do not call it on borrowed
// iterator items. Like IUnknown::Release, it does not return an HRESULT, and
// releasing a nil interface does nothing.
func (o *Object) Release() {
	if hook := o.hook(); hook != nil {
		(*hook).Release(o, (*Object).release)

		return
	}

	o.release()
}

func (o *Object) release() {
	fn, err := o.Method(2)
	if err != nil {
		return
	}

	_ = Call(fn, uintptr(unsafe.Pointer(o)))
	runtime.KeepAlive(o)
}

// Get calls a native scalar getter. T must exactly match its native
// output type. Pointer conversions stay in the Call expression so their storage
// remains alive and stable during native calls and reentrant Go callbacks.
//
//nolint:ireturn // T is a native scalar output, not a Go interface.
func (o *Object) Get[T nativeScalar](slot uintptr) (T, error) {
	if hook := o.hook(); hook != nil {
		return hookValue(*hook, o, slot, "", func(native *Object) (T, error) { return native.get[T](slot) })
	}

	return o.get[T](slot)
}

//nolint:ireturn // T is a native scalar output, not a Go interface.
func (o *Object) get[T nativeScalar](slot uintptr) (T, error) {
	var value T

	fn, err := o.Method(slot)
	if err != nil {
		return value, err
	}

	hr := Call(fn, uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&value)))
	runtime.KeepAlive(o)

	return value, ResultError(hr)
}

// GetArg calls a native getter with one scalar input argument. T must exactly
// match its native output type; arg must use the native argument representation.
//
//nolint:ireturn // T is a native scalar output, not a Go interface.
//go:uintptrescapes
func (o *Object) GetArg[T nativeScalar](slot, arg uintptr) (T, error) {
	if hook := o.hook(); hook != nil {
		return hookValue(*hook, o, slot, scalarArg(arg), func(native *Object) (T, error) { return native.getArg[T](slot, arg) })
	}

	return o.getArg[T](slot, arg)
}

//nolint:ireturn // T is a native scalar output, not a Go interface.
//go:uintptrescapes
func (o *Object) getArg[T nativeScalar](slot, arg uintptr) (T, error) {
	var value T

	fn, err := o.Method(slot)
	if err != nil {
		return value, err
	}

	hr := Call(
		fn,
		uintptr(unsafe.Pointer(o)),
		arg,
		uintptr(unsafe.Pointer(&value)),
	)
	runtime.KeepAlive(o)

	return value, ResultError(hr)
}

// GetObject calls a native interface getter and returns an owned reference.
// Successful calls must return a non-nil interface pointer.
func (o *Object) GetObject[T nativeObject](slot uintptr) (*T, error) {
	if hook := o.hook(); hook != nil {
		return hookObject(*hook, o, slot, "", func(native *Object) (*T, error) { return native.getObject[T](slot) })
	}

	return o.getObject[T](slot)
}

func (o *Object) getObject[T nativeObject](slot uintptr) (*T, error) {
	var value *T

	fn, err := o.Method(slot)
	if err != nil {
		return nil, err
	}

	hr := Call(fn, uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&value)))
	runtime.KeepAlive(o)

	if err := ResultError(hr); err != nil {
		return nil, err
	}

	if value == nil {
		return nil, fmt.Errorf("COM getter at slot %d returned a nil interface", slot)
	}

	return value, nil
}

// GetObjectArg calls a native interface getter with one scalar input argument
// and returns an owned reference. The argument must use its native
// representation. A recording identifies the call by the argument, so it must
// not be a pointer: use [Object.GetObjectStringArg] or
// [Object.GetObjectInt32VariantArg] for these.
//
//go:uintptrescapes
func (o *Object) GetObjectArg[T nativeObject](slot, arg uintptr) (*T, error) {
	if hook := o.hook(); hook != nil {
		return hookObject(*hook, o, slot, scalarArg(arg), func(native *Object) (*T, error) { return native.getObjectArg[T](slot, arg) })
	}

	return o.getObjectArg[T](slot, arg)
}

// GetObjectInt32VariantArg calls a native interface getter with one VT_I4
// VARIANT input and returns an owned reference.
func (o *Object) GetObjectInt32VariantArg[T nativeObject](slot uintptr, input int32) (*T, error) {
	if hook := o.hook(); hook != nil {
		return hookObject(*hook, o, slot, strconv.FormatInt(int64(input), 10), func(native *Object) (*T, error) {
			return native.getObjectInt32VariantArg[T](slot, input)
		})
	}

	return o.getObjectInt32VariantArg[T](slot, input)
}

func (o *Object) getObjectInt32VariantArg[T nativeObject](slot uintptr, input int32) (*T, error) {
	return o.getObjectArg[T](slot, uintptr(unsafe.Pointer(NewInt32Variant(input))))
}

// getObjectArg is GetObjectArg without the hook. arg can be a pointer that is
// converted to uintptr in the call expression.
//
//go:uintptrescapes
func (o *Object) getObjectArg[T nativeObject](slot, arg uintptr) (*T, error) {
	var value *T

	fn, err := o.Method(slot)
	if err != nil {
		return nil, err
	}

	hr := Call(
		fn,
		uintptr(unsafe.Pointer(o)),
		arg,
		uintptr(unsafe.Pointer(&value)),
	)
	runtime.KeepAlive(o)

	if err := ResultError(hr); err != nil {
		return nil, err
	}

	if value == nil {
		return nil, fmt.Errorf("COM getter at slot %d returned a nil interface", slot)
	}

	return value, nil
}

// Invoke runs call with the native interface and the address of the method at
// slot. It is for methods with inputs that the other functions don't support
// and without output, which a recording could not hold. The inputs are not
// recorded either.
func (o *Object) Invoke(slot uintptr, call func(native *Object, fn uintptr) error) error {
	if hook := o.hook(); hook != nil {
		return (*hook).Value(o, slot, "", nil, func(native *Object) error { return native.invoke(slot, call) })
	}

	return o.invoke(slot, call)
}

func (o *Object) invoke(slot uintptr, call func(native *Object, fn uintptr) error) error {
	fn, err := o.Method(slot)
	if err != nil {
		return err
	}

	return call(o, fn)
}

// Put calls a native setter with a scalar argument.
func (o *Object) Put(slot, arg uintptr) error {
	if hook := o.hook(); hook != nil {
		return (*hook).Value(o, slot, scalarArg(arg), nil, func(native *Object) error { return native.put(slot, arg) })
	}

	return o.put(slot, arg)
}

func (o *Object) put(slot, arg uintptr) error {
	fn, err := o.Method(slot)
	if err != nil {
		return err
	}

	hr := Call(fn, uintptr(unsafe.Pointer(o)), arg)
	runtime.KeepAlive(o)

	return ResultError(hr)
}

// Create activates class and returns an owned interface reference for iid.
// T must be the matching native interface wrapper, with Object as its first field.
func Create[T nativeObject](class, iid windows.GUID) (*T, error) {
	if hook := currentHook.Load(); hook != nil {
		return hookCreate[T](*hook, class, iid)
	}

	return create[T](class, iid)
}

func create[T nativeObject](class, iid windows.GUID) (*T, error) {
	var value *T

	hr, _, _ := coCreateInstance.Call(
		uintptr(unsafe.Pointer(&class)),
		0,
		0x1|0x4, // CLSCTX_INPROC_SERVER | CLSCTX_LOCAL_SERVER
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&value)),
	)
	if err := ResultError(hr); err != nil {
		return nil, fmt.Errorf("create COM instance: %w", err)
	}

	if value == nil {
		return nil, errors.New("create COM instance returned a nil interface")
	}

	return value, nil
}

type bstr struct{ ptr *uint16 }

func newBSTR(value string) (bstr, error) {
	units := utf16.Encode([]rune(value))
	// Keep a non-nil input buffer even for an empty string.
	units = append(units, 0)

	p, _, _ := sysAllocStringLen.Call(uintptr(unsafe.Pointer(&units[0])), uintptr(len(units)-1))
	if p == 0 {
		return bstr{}, fmt.Errorf("allocate BSTR: %w", HRESULT(0x8007000e))
	}

	return bstr{ptr: (*uint16)(unsafe.Pointer(p))}, nil
}

func (b bstr) free() {
	// SysFreeString returns void and accepts a nil BSTR.
	_, _, _ = sysFreeString.Call(uintptr(unsafe.Pointer(b.ptr)))
}

func (b bstr) string() string {
	if b.ptr == nil {
		return ""
	}

	n, _, _ := sysStringLen.Call(uintptr(unsafe.Pointer(b.ptr)))
	units := unsafe.Slice(b.ptr, int(n))

	for _, unit := range units {
		if unit >= utf8.RuneSelf {
			return string(utf16.Decode(units))
		}
	}

	// ASCII needs no decoding, so copy it without an intermediate rune slice.
	var value strings.Builder

	value.Grow(len(units))

	for _, unit := range units {
		value.WriteByte(byte(unit))
	}

	return value.String()
}

// String calls a BSTR getter, copies its value, and frees the native string.
func (o *Object) String(slot uintptr) (string, error) {
	if hook := o.hook(); hook != nil {
		return hookValue(*hook, o, slot, "", func(native *Object) (string, error) { return native.getString(slot) })
	}

	return o.getString(slot)
}

func (o *Object) getString(slot uintptr) (string, error) {
	value, err := o.get[bstr](slot)
	defer value.free()

	if err != nil {
		return "", err
	}

	return value.string(), nil
}

// Variant is the 24-byte VARIANT layout on both supported Windows architectures.
// Native 64-bit ABIs pass this aggregate by address. Only VT_EMPTY and VT_I4
// are needed for local Connect and one-based Task Scheduler collection indices;
// GetDate reads VT_DATE outputs.
type Variant struct {
	Type     uint16
	reserved [3]uint16
	Value    int64
	padding  [8]byte
}

// The x64 ABI requires caller-owned aggregate arguments to be 16-byte aligned.
// Go only guarantees eight-byte alignment for VARIANT, so reserve padding and
// align explicitly. The same storage is also valid on arm64.
type variantStorage [39]byte

func (s *variantStorage) variant() *Variant {
	offset := -uintptr(unsafe.Pointer(s)) & 15

	return (*Variant)(unsafe.Add(unsafe.Pointer(s), offset))
}

// GetObjectStringArg calls a native interface getter with one BSTR input and
// returns an owned reference. The temporary BSTR is freed before returning.
func (o *Object) GetObjectStringArg[T nativeObject](slot uintptr, input string) (*T, error) {
	if hook := o.hook(); hook != nil {
		return hookObject(*hook, o, slot, input, func(native *Object) (*T, error) { return native.getObjectStringArg[T](slot, input) })
	}

	return o.getObjectStringArg[T](slot, input)
}

func (o *Object) getObjectStringArg[T nativeObject](slot uintptr, input string) (*T, error) {
	value, err := newBSTR(input)
	if err != nil {
		return nil, err
	}
	defer value.free()

	return o.getObjectArg[T](slot, uintptr(unsafe.Pointer(value.ptr)))
}

// PutString calls a setter with a BSTR input, freeing the temporary string.
func (o *Object) PutString(slot uintptr, input string) error {
	if hook := o.hook(); hook != nil {
		return (*hook).Value(o, slot, input, nil, func(native *Object) error { return native.putString(slot, input) })
	}

	return o.putString(slot, input)
}

func (o *Object) putString(slot uintptr, input string) error {
	value, err := newBSTR(input)
	if err != nil {
		return err
	}
	defer value.free()

	return o.put(slot, uintptr(unsafe.Pointer(value.ptr)))
}

// Variant types read by GetDate.
const (
	vtEmpty = 0
	vtNull  = 1
	vtDate  = 7
)

// GetDate calls a native getter with a VARIANT output that holds a VT_DATE.
// ok is false for VT_EMPTY and VT_NULL, which WUA returns for a date that has
// never been set. Any other type is an error. The VARIANT is cleared before
// returning.
func (o *Object) GetDate(slot uintptr) (DATE, bool, error) {
	hook := o.hook()
	if hook == nil {
		return o.getDate(slot)
	}

	// A date that is not set is recorded as null.
	date, err := hookValue(*hook, o, slot, "", func(native *Object) (*DATE, error) {
		date, ok, err := native.getDate(slot)
		if !ok {
			return nil, err
		}

		return &date, err
	})
	if err != nil || date == nil {
		return 0, false, err
	}

	return *date, true, nil
}

func (o *Object) getDate(slot uintptr) (DATE, bool, error) {
	fn, err := o.Method(slot)
	if err != nil {
		return 0, false, err
	}

	v := NewEmptyVariant()

	hr := Call(fn, uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(v)))
	runtime.KeepAlive(o)

	if err := ResultError(hr); err != nil {
		return 0, false, err
	}

	defer func() {
		_ = Call(variantClear.Addr(), uintptr(unsafe.Pointer(v)))
	}()

	switch v.Type {
	case vtEmpty, vtNull:
		return 0, false, nil
	case vtDate:
		return DATE(math.Float64frombits(uint64(v.Value))), true, nil
	default:
		return 0, false, fmt.Errorf("unexpected VARIANT type %d, want VT_DATE", v.Type)
	}
}

// NewEmptyVariant returns caller-owned, 16-byte-aligned VT_EMPTY storage.
// It contains no resources requiring VariantClear.
func NewEmptyVariant() *Variant { return new(variantStorage).variant() }

// NewInt32Variant returns caller-owned, 16-byte-aligned VT_I4 storage.
// It contains no resources requiring VariantClear.
func NewInt32Variant(value int32) *Variant {
	v := NewEmptyVariant()
	v.Type = 3
	v.Value = int64(value)

	return v
}

// StringArg calls a BSTR getter with one input argument, copies its value,
// and frees the native string.
//
//go:uintptrescapes
func (o *Object) StringArg(slot, arg uintptr) (string, error) {
	value, err := o.GetArg[bstr](slot, arg)
	defer value.free()

	if err != nil {
		return "", err
	}

	return value.string(), nil
}
