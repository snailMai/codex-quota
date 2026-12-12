package main

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

type quotaWindow struct {
	percent int
	valid   bool
	resetAt int64
}

type quotas struct {
	Five, Weekly quotaWindow
}

var (
	ole32          = syscall.NewLazyDLL("ole32.dll")
	oleAut         = syscall.NewLazyDLL("oleaut32.dll")
	coInitializeEx = ole32.NewProc("CoInitializeEx")
	coUninitialize = ole32.NewProc("CoUninitialize")
	coCreate       = ole32.NewProc("CoCreateInstance")
	allocBSTR      = oleAut.NewProc("SysAllocString")
	freeBSTR       = oleAut.NewProc("SysFreeString")
	bstrLen        = oleAut.NewProc("SysStringLen")
	variantClear   = oleAut.NewProc("VariantClear")

	automationClass  = syscall.GUID{Data1: 0xe22ad333, Data2: 0xb25f, Data3: 0x460c, Data4: [8]byte{0x83, 0xd0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xc9}}
	automationIID    = syscall.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	usageDescription = regexp.MustCompile(`(?i)^\s*(?:5-hour usage:\s*([0-9]{1,3})% left\.\s*)?Weekly usage:\s*([0-9]{1,3})% left\.?\s*$`)
)

// Method slots and property IDs follow the Windows SDK UIAutomationClient interfaces.
const (
	releaseSlot                 = 2
	elementFromHandleSlot       = 6
	createPropertyConditionSlot = 23
	createAndConditionSlot      = 25
	findFirstSlot               = 5
	getCurrentPropertyValueSlot = 10
	treeScopeDescendants        = 4
	controlTypeProperty         = 30003
	nameProperty                = 30005
	fullDescriptionProperty     = 30159
	buttonControlType           = 50000
	variantInt32                = 3
	variantBSTR                 = 8
)

type automationObject struct {
	vtable *[44]uintptr
}

// VARIANT includes room for a two-pointer record on Windows x64.
type automationVariant struct {
	kind uint16
	_    [3]uint16
	data uintptr
	_    uintptr
}

func (o *automationObject) release() {
	syscall.SyscallN(o.vtable[releaseSlot], uintptr(unsafe.Pointer(o)))
}

func automationError(method string, result uintptr) error {
	if int32(result) < 0 {
		return fmt.Errorf("%s returned HRESULT 0x%08x", method, uint32(result))
	}
	return nil
}

type quotaReader struct {
	automation     *automationObject
	condition      *automationObject
	modelCondition *automationObject
}

func (r *quotaReader) open() error {
	result, _, _ := coCreate.Call(uintptr(unsafe.Pointer(&automationClass)), 0, 1,
		uintptr(unsafe.Pointer(&automationIID)), uintptr(unsafe.Pointer(&r.automation)))
	if err := automationError("CoCreateInstance", result); err != nil {
		return err
	}

	name, _, _ := allocBSTR.Call(uintptr(unsafe.Pointer(u16("Usage"))))
	if name == 0 {
		return fmt.Errorf("could not allocate Usage name")
	}
	defer freeBSTR.Call(name)
	nameCondition, err := r.propertyCondition(nameProperty, automationVariant{kind: variantBSTR, data: name})
	if err != nil {
		return err
	}
	defer nameCondition.release()
	buttonCondition, err := r.propertyCondition(controlTypeProperty, automationVariant{kind: variantInt32, data: buttonControlType})
	if err != nil {
		return err
	}
	defer buttonCondition.release()
	result, _, _ = syscall.SyscallN(r.automation.vtable[createAndConditionSlot],
		uintptr(unsafe.Pointer(r.automation)), uintptr(unsafe.Pointer(nameCondition)),
		uintptr(unsafe.Pointer(buttonCondition)), uintptr(unsafe.Pointer(&r.condition)))
	return automationError("CreateAndCondition", result)
}

func (r *quotaReader) propertyCondition(property uintptr, value automationVariant) (*automationObject, error) {
	var condition *automationObject
	// The Windows x64 calling convention passes VARIANT by reference.
	result, _, _ := syscall.SyscallN(r.automation.vtable[createPropertyConditionSlot],
		uintptr(unsafe.Pointer(r.automation)), property, uintptr(unsafe.Pointer(&value)),
		uintptr(unsafe.Pointer(&condition)))
	return condition, automationError("CreatePropertyCondition", result)
}

func (r *quotaReader) close() {
	if r.modelCondition != nil {
		r.modelCondition.release()
	}
	if r.condition != nil {
		r.condition.release()
	}
	if r.automation != nil {
		r.automation.release()
	}
	*r = quotaReader{}
}

func parseQuotaDescription(description string) quotas {
	m := usageDescription.FindStringSubmatch(description)
	if m == nil {
		return quotas{}
	}
	percent := func(text string) quotaWindow {
		n, err := strconv.Atoi(text)
		if err != nil || n > 100 {
			return quotaWindow{}
		}
		return quotaWindow{percent: n, valid: true}
	}
	return quotas{Five: percent(m[1]), Weekly: percent(m[2])}
}

func (r *quotaReader) read(host uintptr) (quotas, error) {
	var root *automationObject
	result, _, _ := syscall.SyscallN(r.automation.vtable[elementFromHandleSlot],
		uintptr(unsafe.Pointer(r.automation)), host, uintptr(unsafe.Pointer(&root)))
	if err := automationError("ElementFromHandle", result); err != nil || root == nil {
		return quotas{}, err
	}
	defer root.release()
	var button *automationObject
	result, _, _ = syscall.SyscallN(root.vtable[findFirstSlot], uintptr(unsafe.Pointer(root)),
		treeScopeDescendants, uintptr(unsafe.Pointer(r.condition)), uintptr(unsafe.Pointer(&button)))
	if err := automationError("FindFirst", result); err != nil || button == nil {
		return quotas{}, err
	}
	defer button.release()
	var value automationVariant
	defer func() { variantClear.Call(uintptr(unsafe.Pointer(&value))) }()
	result, _, _ = syscall.SyscallN(button.vtable[getCurrentPropertyValueSlot], uintptr(unsafe.Pointer(button)),
		fullDescriptionProperty, uintptr(unsafe.Pointer(&value)))
	if err := automationError("GetCurrentPropertyValue", result); err != nil || value.kind != variantBSTR || value.data == 0 {
		return quotas{}, err
	}
	length, _, _ := bstrLen.Call(value.data)
	if length > 512 {
		return quotas{}, nil
	}
	description := syscall.UTF16ToString(unsafe.Slice((*uint16)(value.text()), int(length)))
	return parseQuotaDescription(description), nil
}

func (v *automationVariant) text() unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&v.data))
}

type fetchResult struct {
	host  uintptr
	value quotas
	err   error
}

func runQuotaReader(ctx context.Context, requests <-chan uintptr, results chan<- fetchResult, models <-chan modelRequest) {
	// The UI Automation client runs in an MTA without any windows of its own.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	status, _, _ := coInitializeEx.Call(0, 0)
	initErr := automationError("CoInitializeEx", status)
	if initErr == nil {
		defer coUninitialize.Call()
	}
	var reader quotaReader
	defer reader.close()
	logs := newResetLogReader()
	ensureOpen := func() error {
		if initErr != nil || reader.condition != nil {
			return initErr
		}
		err := reader.open()
		if err != nil {
			reader.close()
		}
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return
		case host := <-requests:
			result := fetchResult{host: host, err: ensureOpen()}
			if result.err == nil {
				result.value, result.err = reader.read(host)
				if result.value.Five.valid || result.value.Weekly.valid {
					now := time.Now()
					result.value = logs.read(now).apply(result.value, now)
				}
			}
			results <- result
		case request := <-models:
			var bounds rect
			if ensureOpen() == nil && request.ctx.Err() == nil {
				bounds = reader.modelButton(request)
			}
			request.reply <- bounds
		}
	}
}

func child(ctx context.Context, exe string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}
