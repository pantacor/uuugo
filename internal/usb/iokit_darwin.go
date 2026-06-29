//go:build darwin

// macOS USB backend for uuugo.
//
// Unlike Linux (a stable usbfs file/ioctl ABI), macOS exposes USB only through
// IOKit. There is no lower-level door. This backend therefore talks to IOKit —
// but it does so at RUNTIME via dlopen/dlsym (using ebitengine/purego), so the
// BUILD stays cgo-free and needs no Xcode SDK. The same binary runs on stock
// macOS because IOKit.framework is always present.
//
// ┌──────────────────────────────────────────────────────────────────────────┐
// │ VALIDATION STATUS                                                          │
// │  - Cross-compiles for darwin/arm64 and darwin/amd64 (verified on Linux).   │
// │  - Enumeration (enum_darwin.go) uses only named IOKit/CF functions and is  │
// │    low-risk; `uuugo -lsusb` is the quickest on-device sanity check.        │
// │  - Transfers go through the IOKit CFPlugin COM vtable (device_darwin.go,   │
// │    iface_darwin.go). The UUIDs and vtable indices below are reconstructed  │
// │    from IOKit's IOUSBLib.h / IOCFPlugIn.h and MUST be verified on a Mac     │
// │    against those headers (see notes/macos.md). They are isolated here so   │
// │    fixing them is a one-file change.                                        │
// └──────────────────────────────────────────────────────────────────────────┘
package usb

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// CoreFoundation / IOKit constants.
const (
	kCFStringEncodingUTF8 = 0x08000100
	kCFNumberSInt16Type   = 2
	kCFNumberSInt32Type   = 3
	kIOMainPortDefault    = 0 // mach_port_t 0 (a.k.a. kIOMasterPortDefault)
	kIOReturnSuccess      = 0
)

// IOReturn error codes we act on (verified via tools/iokit_probe). They live in
// the upper-half of the 32-bit code space, so compare against uint32(hr).
const (
	kIOReturnExclusiveAccess = 0xe00002c5 // device/interface already owned (kernel driver)
	kIOReturnTimeout         = 0xe00002d6 // generic IOKit timeout
	kIOUSBTransactionTimeout = 0xe0004051 // USB transaction timed out

	// kUSBReEnumerateCaptureDeviceMask (USB.h, bit 30): USBDeviceReEnumerate with
	// this option terminates every kernel driver attached to the device and its
	// interfaces (e.g. the HID dext that owns an i.MX SDP ROM) and captures the
	// device for exclusive userspace use. Needs root or the
	// com.apple.vm.device-access entitlement. This is how libusb claims HID i.MX.
	kUSBReEnumerateCaptureDeviceMask = 0x40000000
)

// IOKit COM vtable indices. The first four slots are the IUnknown "C guts"
// (_reserved, QueryInterface, AddRef, Release). The remaining indices are the
// declaration order of the function pointers in the corresponding interface
// struct in IOUSBLib.h. These were verified against the MacOSX SDK headers by a
// compile-time `offsetof(iface, member)/sizeof(void*)` probe (see notes/macos.md),
// so they are authoritative for the base (unversioned) device/interface IDs.
const (
	// IUnknown (all IOKit COM interfaces).
	comQueryInterface = 1
	comAddRef         = 2
	comRelease        = 3

	// IOUSBDeviceInterface (kIOUSBDeviceInterfaceID). The *Seize and *TO slots
	// only exist on the versioned interface (kIOUSBDeviceInterfaceID500); the
	// base methods sit at the same indices in both (the 500 struct is a superset).
	devUSBDeviceOpen                 = 8
	devUSBDeviceClose                = 9
	devGetConfigurationDescriptorPtr = 21
	devSetConfiguration              = 23
	devResetDevice                   = 25
	devDeviceRequest                 = 26
	devCreateInterfaceIterator       = 28
	devUSBDeviceOpenSeize            = 29 // 500+
	devDeviceRequestTO               = 30 // 500+
	devUSBDeviceReEnumerate          = 37 // 500+ (used for device capture)

	// IOUSBInterfaceInterface (kIOUSBInterfaceInterfaceID / ...ID500).
	intfCreateInterfaceAsyncEventSource = 4
	intfUSBInterfaceOpen                = 8
	intfUSBInterfaceClose               = 9
	intfGetNumEndpoints                 = 19
	intfGetPipeProperties               = 26
	intfAbortPipe                       = 28
	intfClearPipeStall                  = 30
	intfReadPipe                        = 31
	intfWritePipe                       = 32
	intfReadPipeAsync                   = 33
	intfWritePipeAsync                  = 34
	intfReadPipeTO                      = 39 // 500+
	intfWritePipeTO                     = 40 // 500+
	intfReadPipeAsyncTO                 = 41 // 500+
	intfWritePipeAsyncTO                = 42 // 500+
	intfUSBInterfaceOpenSeize           = 44 // 500+
)

// CFUUID raw bytes (16 each) for the plugin/interface IDs (IOUSBLib.h,
// IOCFPlugIn.h). Verified byte-for-byte against the SDK via CFUUIDGetUUIDBytes
// in the offsetof probe (see notes/macos.md).
var (
	uuidIOCFPlugInInterfaceID = [16]byte{
		0xC2, 0x44, 0xE8, 0x58, 0x10, 0x9C, 0x11, 0xD4,
		0x91, 0xD4, 0x00, 0x50, 0xE4, 0xC6, 0x42, 0x6F}
	uuidIOUSBDeviceUserClientTypeID = [16]byte{
		0x9D, 0xC7, 0xB7, 0x80, 0x9E, 0xC0, 0x11, 0xD4,
		0xA5, 0x4F, 0x00, 0x0A, 0x27, 0x05, 0x28, 0x61}
	uuidIOUSBDeviceInterfaceID = [16]byte{
		0x5C, 0x81, 0x87, 0xD0, 0x9E, 0xF3, 0x11, 0xD4,
		0x8B, 0x45, 0x00, 0x0A, 0x27, 0x05, 0x28, 0x61}
	uuidIOUSBInterfaceUserClientTypeID = [16]byte{
		0x2D, 0x97, 0x86, 0xC6, 0x9E, 0xF3, 0x11, 0xD4,
		0xAD, 0x51, 0x00, 0x0A, 0x27, 0x05, 0x28, 0x61}
	uuidIOUSBInterfaceInterfaceID = [16]byte{
		0x73, 0xC9, 0x7A, 0xE8, 0x9E, 0xF3, 0x11, 0xD4,
		0xB1, 0xD0, 0x00, 0x0A, 0x27, 0x05, 0x28, 0x61}

	// Versioned (500) interfaces — strict supersets that add the timeout-capable
	// transfer methods (DeviceRequestTO/ReadPipeTO/WritePipeTO) and the seize
	// opens. Available since macOS 10.7.3, so present on every supported Mac; the
	// code falls back to the base IDs above if QueryInterface ever fails.
	uuidIOUSBDeviceInterfaceID500 = [16]byte{
		0xA3, 0x3C, 0xF0, 0x47, 0x4B, 0x5B, 0x48, 0xE2,
		0xB5, 0x7D, 0x02, 0x07, 0xFC, 0xEA, 0xE1, 0x3B}
	uuidIOUSBInterfaceInterfaceID500 = [16]byte{
		0x6C, 0x0D, 0x38, 0xC3, 0xB0, 0x93, 0x4E, 0xA7,
		0x80, 0x9B, 0x09, 0xFB, 0x5D, 0xDD, 0xAC, 0x16}
)

// Bound IOKit / CoreFoundation functions (resolved by dlsym at runtime).
// Opaque CoreFoundation/IOKit object references are modeled as unsafe.Pointer
// (purego supports it for both args and returns), which keeps the FFI boundary
// type-clean and free of uintptr<->Pointer round-trips. io_object_t /
// io_iterator_t are mach port integers, so they stay uint32.
var (
	loadOnce sync.Once
	loadErr  error

	ioServiceMatching                 func(name string) unsafe.Pointer
	ioServiceGetMatchingServices      func(mainPort uint32, matching unsafe.Pointer, existing *uint32) int32
	ioIteratorNext                    func(iterator uint32) uint32
	ioObjectRelease                   func(obj uint32) int32
	ioRegistryEntryCreateCFProperty   func(entry uint32, key, allocator unsafe.Pointer, options uint32) unsafe.Pointer
	ioCreatePlugInInterfaceForService func(service uint32, pluginType, interfaceType unsafe.Pointer, theInterface *unsafe.Pointer, score *int32) int32

	cfStringCreateWithCString      func(alloc unsafe.Pointer, cstr string, encoding uint32) unsafe.Pointer
	cfRelease                      func(cf unsafe.Pointer)
	cfNumberGetValue               func(number unsafe.Pointer, theType int, valuePtr unsafe.Pointer) bool
	cfStringGetCString             func(theString unsafe.Pointer, buffer *byte, bufferSize int, encoding uint32) bool
	cfUUIDGetConstantUUIDWithBytes func(alloc unsafe.Pointer, b0, b1, b2, b3, b4, b5, b6, b7, b8, b9, b10, b11, b12, b13, b14, b15 uint8) unsafe.Pointer

	// CFRunLoop, for the async transfer event loop (see async_darwin.go).
	cfRunLoopGetCurrent   func() unsafe.Pointer
	cfRunLoopRun          func()
	cfRunLoopStop         func(rl unsafe.Pointer)
	cfRunLoopAddSource    func(rl, source, mode unsafe.Pointer)
	cfRunLoopRemoveSource func(rl, source, mode unsafe.Pointer)

	cfRunLoopDefaultMode unsafe.Pointer // CFStringRef constant, resolved by dlsym
	asyncCallbackPtr     uintptr        // IOAsyncCallback1 C function pointer
)

func loadIOKit() error {
	loadOnce.Do(func() {
		iokit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = fmt.Errorf("dlopen IOKit: %w", err)
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			loadErr = fmt.Errorf("dlopen CoreFoundation: %w", err)
			return
		}
		purego.RegisterLibFunc(&ioServiceMatching, iokit, "IOServiceMatching")
		purego.RegisterLibFunc(&ioServiceGetMatchingServices, iokit, "IOServiceGetMatchingServices")
		purego.RegisterLibFunc(&ioIteratorNext, iokit, "IOIteratorNext")
		purego.RegisterLibFunc(&ioObjectRelease, iokit, "IOObjectRelease")
		purego.RegisterLibFunc(&ioRegistryEntryCreateCFProperty, iokit, "IORegistryEntryCreateCFProperty")
		purego.RegisterLibFunc(&ioCreatePlugInInterfaceForService, iokit, "IOCreatePlugInInterfaceForService")

		purego.RegisterLibFunc(&cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&cfNumberGetValue, cf, "CFNumberGetValue")
		purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
		purego.RegisterLibFunc(&cfUUIDGetConstantUUIDWithBytes, cf, "CFUUIDGetConstantUUIDWithBytes")

		purego.RegisterLibFunc(&cfRunLoopGetCurrent, cf, "CFRunLoopGetCurrent")
		purego.RegisterLibFunc(&cfRunLoopRun, cf, "CFRunLoopRun")
		purego.RegisterLibFunc(&cfRunLoopStop, cf, "CFRunLoopStop")
		purego.RegisterLibFunc(&cfRunLoopAddSource, cf, "CFRunLoopAddSource")
		purego.RegisterLibFunc(&cfRunLoopRemoveSource, cf, "CFRunLoopRemoveSource")
		// CFRunLoop matches modes by string value (CFEqual), not pointer identity,
		// so a CFString equal to the kCFRunLoopDefaultMode constant works as the
		// mode and avoids dereferencing a dlsym'd data symbol. Held for process life.
		cfRunLoopDefaultMode = cfStr("kCFRunLoopDefaultMode")
		asyncCallbackPtr = purego.NewCallback(asyncCallback)
	})
	return loadErr
}

// cfUUID builds a constant CFUUIDRef from 16 raw bytes.
func cfUUID(b [16]byte) unsafe.Pointer {
	return cfUUIDGetConstantUUIDWithBytes(nil,
		b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7],
		b[8], b[9], b[10], b[11], b[12], b[13], b[14], b[15])
}

// cfStr creates a CFStringRef from a Go string (caller must cfRelease it).
func cfStr(s string) unsafe.Pointer {
	return cfStringCreateWithCString(nil, s, kCFStringEncodingUTF8)
}

const ptrSize = unsafe.Sizeof(uintptr(0))

// comCall invokes method `index` of an IOKit COM interface. `iface` is the
// interface pointer (a pointer to a pointer-to-vtable). The first argument to
// every COM method is the interface pointer itself ("self").
//
// The //go:uintptrescapes pragma is REQUIRED for GC safety: callers pass pointer
// out-params as uintptr(unsafe.Pointer(&x)) directly in the comCall(...) call.
// Without the pragma, that uintptr is an opaque integer by the time it reaches
// purego.SyscallN, so SyscallN's own pragma can't see it — and a stack-grow
// between here and the C call could relocate a stack-allocated &x, leaving IOKit
// to read/write a stale address. The pragma forces those referents to the heap
// (stable) and keeps them alive for the whole call. (Mirrors purego.SyscallN.)
//
// The return is narrowed to int32 because IOReturn is a signed 32-bit
// kern_return_t; the upper 32 bits of the return register are undefined on the
// amd64 SysV ABI, so comparing the raw 64-bit value could misread success.
//
//go:uintptrescapes
func comCall(iface unsafe.Pointer, index int, args ...uintptr) int32 {
	vtable := *(*unsafe.Pointer)(iface)
	fn := *(*uintptr)(unsafe.Add(vtable, uintptr(index)*ptrSize))
	call := make([]uintptr, 0, len(args)+1)
	call = append(call, uintptr(iface))
	call = append(call, args...)
	r1, _, _ := purego.SyscallN(fn, call...)
	return int32(uint32(r1))
}

// usbErr maps an IOReturn from a transfer to a Go error, translating the timeout
// codes to *ErrTimeout so the protocol layer retries them exactly as it does on
// Linux (hidreport.retry / the fastboot+script loops match on *usb.ErrTimeout).
func usbErr(op string, hr int32) error {
	switch uint32(hr) {
	case kIOReturnTimeout, kIOUSBTransactionTimeout:
		return &ErrTimeout{Op: op}
	}
	return fmt.Errorf("usb %s: failed (0x%x)", op, uint32(hr))
}

// queryInterface performs the COM QueryInterface call. The interface ID is a
// CFUUIDBytes (16-byte struct) passed BY VALUE, which on the LP64 little-endian
// macOS ABI occupies two consecutive integer argument registers — so we pass it
// as two uintptr halves. Returns the resolved interface pointer or nil.
func queryInterface(iface unsafe.Pointer, id [16]byte) unsafe.Pointer {
	lo := *(*uintptr)(unsafe.Pointer(&id[0]))
	hi := *(*uintptr)(unsafe.Pointer(&id[8]))
	var out unsafe.Pointer
	hr := comCall(iface, comQueryInterface, lo, hi, uintptr(unsafe.Pointer(&out)))
	if hr != 0 || out == nil {
		return nil
	}
	return out
}

// cfNumberU32 reads a CFNumber property of an IORegistry entry as uint32.
func cfNumberU32(entry uint32, key string) (uint32, bool) {
	k := cfStr(key)
	defer cfRelease(k)
	num := ioRegistryEntryCreateCFProperty(entry, k, nil, 0)
	if num == nil {
		return 0, false
	}
	defer cfRelease(num)
	var v uint32
	if !cfNumberGetValue(num, kCFNumberSInt32Type, unsafe.Pointer(&v)) {
		return 0, false
	}
	return v, true
}

// cfStringProp reads a CFString property of an IORegistry entry.
func cfStringProp(entry uint32, key string) string {
	k := cfStr(key)
	defer cfRelease(k)
	s := ioRegistryEntryCreateCFProperty(entry, k, nil, 0)
	if s == nil {
		return ""
	}
	defer cfRelease(s)
	buf := make([]byte, 256)
	if !cfStringGetCString(s, &buf[0], len(buf), kCFStringEncodingUTF8) {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(buf[:n])
}
