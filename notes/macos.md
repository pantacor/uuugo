# macOS backend (IOKit at runtime, no cgo, no SDK)

This branch adds a macOS USB backend so `uuugo` builds and runs on a Mac without
cgo and without the Xcode SDK. It talks to **IOKit at runtime** via
`dlopen`/`dlsym` (using `github.com/ebitengine/purego`). The same `usb.Device`
interface backs both Linux (usbfs) and macOS (IOKit); nothing above
`internal/usb` changes.

Files (all `//go:build darwin`):

- `iokit_darwin.go` — dlopen IOKit + CoreFoundation, bind the named functions,
  the COM/vtable call helper, and the version-sensitive constants (UUIDs +
  vtable indices).
- `enum_darwin.go` — `Enumerate()` and the `Open`-side device lookup.
- `device_darwin.go` — `Open`, control transfers (`DeviceRequest`), endpoint
  discovery (`GetConfigurationDescriptorPtr` → shared `parseEndpoints`), cleanup.
- `iface_darwin.go` — interface/pipe setup and `BulkTransfer` (bulk + interrupt).

## Validation status

| Part | Status |
|---|---|
| Cross-compiles `darwin/arm64` + `darwin/amd64` (from Linux) | ✅ verified |
| `go vet` clean on darwin files | ✅ verified |
| Linux path + tests unaffected | ✅ verified |
| Enumeration (`-lsusb`) | ⚠️ needs on-device check (low risk: named funcs only) |
| Control / bulk / interrupt transfers | ⚠️ needs on-device check (COM vtable) |

**This has not been run on a Mac yet.** It is a complete, compiling foundation
to continue from on real hardware. Start by validating enumeration, then
transfers.

## First on-device check

```sh
go build -o uuugo ./cmd/uuugo
./uuugo -lsusb          # should list attached i.MX/fastboot devices
```

`-lsusb` exercises only the named IOKit/CoreFoundation functions (no COM vtable),
so it's the quickest signal that dlopen + property reads work. If devices show
up with correct VID/PID, enumeration is good.

Then try a transfer, e.g. against a board in fastboot mode:

```sh
sudo ./uuugo FB: getvar max-download-size
```

(USB device/interface claiming on macOS usually needs root, and for HID-class
devices the kernel HID driver may hold the interface — see "Known risks".)

## What MUST be verified against the SDK headers

The COM glue depends on two sets of constants that are reconstructed from the
IOKit headers and **must be checked** against the SDK on the Mac:

- `/System/Library/Frameworks/IOKit.framework/Headers/usb/IOUSBLib.h`
- `/System/Library/Frameworks/IOKit.framework/Headers/IOCFPlugIn.h`

1. **CFUUID bytes** in `iokit_darwin.go` (`uuidIOCFPlugInInterfaceID`,
   `uuidIOUSBDeviceUserClientTypeID`, `uuidIOUSBDeviceInterfaceID`,
   `uuidIOUSBInterfaceUserClientTypeID`, `uuidIOUSBInterfaceInterfaceID`) — must
   match the `CFUUIDGetConstantUUIDWithBytes(...)` byte lists in the headers.

2. **Vtable indices** (`dev*`, `intf*`, `com*` consts) — these are the position
   of each function pointer in `IOUSBDeviceInterface` / `IOUSBInterfaceInterface`
   (after the 4 `IUnknown` slots). If a transfer returns a wild error or
   crashes, an index is almost certainly off by one. Count them straight from
   the struct definitions in `IOUSBLib.h`.

If you want richer features (timeouts), switch to a versioned interface ID
(e.g. `kIOUSBDeviceInterfaceID500`, `kIOUSBInterfaceInterfaceID650`) and use the
`...TO` pipe methods (`ReadPipeTO`/`WritePipeTO`) — those have different UUIDs
and longer vtables, but the same calling pattern.

## Known risks / limitations

- **Claiming.** `USBDeviceOpen` / `USBInterfaceOpen` can fail with
  `kIOReturnExclusiveAccess` if a kernel driver owns the device (common for
  HID-class i.MX serial-download). Running as root helps; otherwise the seize
  variants (`USBDeviceOpenSeize` / `USBInterfaceOpenSeize`, different vtable
  slots) force it. libuuu has the same macOS caveat.
- **Timeouts** aren't honored: the base `ReadPipe`/`WritePipe` are synchronous
  with no timeout argument. Use the `...TO` variants for timeouts.
- **locationID as path.** macOS has no sysfs port string, so `DeviceInfo.Path`
  is the IOKit `locationID` (hex). The `-m` filter matches on that value.
- **Struct-by-value in QueryInterface.** The interface ID is a 16-byte
  `CFUUIDBytes` passed by value; it's marshalled as two `uintptr` halves, which
  is correct for the little-endian LP64 ABI on both arm64 and amd64. If
  QueryInterface ever returns garbage, this is the place to double-check.

## Why not reimplement IOKit?

macOS exposes USB only through IOKit (no usbfs equivalent), and Apple guarantees
only libSystem, not the raw syscall/Mach-trap ABI. Calling IOKit at runtime via
dlsym is the cgo-free option that stays on Apple's supported interface. See the
header comment in `iokit_darwin.go`.
