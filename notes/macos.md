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
| Native `darwin/arm64` build + `go vet` + `go test ./...` | ✅ verified on-device |
| Linux path + tests unaffected | ✅ verified |
| CFUUID bytes (all 5) vs SDK | ✅ verified (offsetof probe, see below) |
| COM vtable indices vs SDK | ✅ verified (offsetof probe) — **fixed a +2 error** |
| `IOUSBDevRequest` struct layout vs SDK | ✅ verified (offsetof probe) — **fixed a pad bug** |
| Enumeration (`-lsusb -a`) | ✅ verified on-device (12 real devices, VID/PID match `system_profiler`) |
| COM plugin + `QueryInterface` marshalling | ✅ verified on-device (12/13 devices; `TestCOMQueryInterface`, `-tags hwtest`) |
| Versioned `QueryInterface` (`...ID500`) | ✅ verified on-device |
| **Device capture** (evict HID dext via `USBDeviceReEnumerate`) | ✅ on real i.MX6ULL (needs root) |
| Control transfer (`DeviceRequestTO`) | ✅ on real i.MX6ULL (SDP cmd/data) |
| Interrupt-IN / interrupt-OUT (async) | ✅ on real i.MX6ULL |
| **Full SDP→SDPV→U-Boot→fastboot** (one command) | ✅ on real i.MX6ULL (685 KB write, reproducible) |
| Fastboot transport (`getvar`, `ucmd bmode usb`) | ✅ on real i.MX6ULL |

The backend is **validated end-to-end on a real i.MX6ULL** (Apple Silicon Mac).
`uuugo full-boot.lst` runs the complete serial-download chain — SDP boots the SPL,
SDPV streams ~685 KB of u-boot-proper and jumps, U-Boot comes up and the board
lands in fastboot — in a single command, matching NXP `uuu`.

### Async transfers (the key to making capture work)

Synchronous IOKit pipe methods (`ReadPipe`/`WritePipe`, even the `*TO` variants)
**abort an interrupt-OUT data stream once the device has been captured**
(`USBDeviceReEnumerate`), which is required to evict the HID dext. libusb avoids
this by using the **async** pipe methods on a CFRunLoop, and so does uuugo
(`async_darwin.go`): each open interface runs a `CFRunLoop` on a dedicated
OS-locked goroutine, transfers are submitted via `ReadPipeAsync`/`WritePipeAsync`
with a `purego.NewCallback` completion handler, and an `AbortPipe` watchdog
enforces timeouts (interrupt pipes have no native timeout). This is what fixed the
SDPV write.

### Hardening pass (adversarial code audit)

A multi-agent review of the four darwin files surfaced ten confirmed issues, all
fixed on this branch:

- **GC safety (critical).** `comCall` now carries `//go:uintptrescapes` (mirroring
  `purego.SyscallN`) so pointer out-params passed as `uintptr(unsafe.Pointer(&x))`
  are forced to the heap and kept alive across the call. Before, escape analysis
  left `&req`/`&size`/`&iter`/… on the stack; a stack-grow mid-call could relocate
  them and IOKit would read/write a stale address. `go build -gcflags=-m` now shows
  these "moved to heap".
- **Return width.** `comCall` returns `int32` (`int32(uint32(r1))`); `IOReturn` is a
  signed 32-bit `kern_return_t` and the upper bits of the return register are
  undefined on the amd64 SysV ABI, so the old 64-bit compare could misread success.
- **HID seize.** `USBDeviceOpen`/`USBInterfaceOpen` retry with the `*OpenSeize`
  variants on `kIOReturnExclusiveAccess` — required because an i.MX SDP/SDPS ROM
  enumerates as HID, so `IOHIDFamily` claims the interface.
- **Timeouts honored.** Transfers use `DeviceRequestTO`/`ReadPipeTO`/`WritePipeTO`
  (via the 500 interfaces) with the caller's deadline, and map `kIOReturnTimeout`/
  `kIOUSBTransactionTimeout` to `*usb.ErrTimeout` so the protocol-layer retry logic
  works exactly as on Linux. The base no-timeout methods remain a fallback.
- **Interface-close on error.** A separate `intfOpened` flag ensures `Close` calls
  `USBInterfaceClose` even if a step after open fails (avoids leaving a seized
  interface).
- **Checked `SetConfiguration`** return; inlined the bulk buffer pointer.

Rejected (non-issues): plugin teardown via `Release` (matches libusb), pipe-stall
auto-recovery (Linux doesn't either), `findService` ambiguity (Path always set),
and `darwinDevice` concurrency (single-goroutine by design).

### Two bugs caught at the desk (no board needed)

Verifying the reconstructed constants against the SDK with a compile-time probe
(below) surfaced two transfer-breaking bugs, both now fixed:

1. **`IOUSBInterfaceInterface` indices were off by +2** for everything past
   `USBInterfaceClose` (`GetNumEndpoints` 17→19, `GetPipeProperties` 24→26,
   `ClearPipeStall` 28→30, `ReadPipe` 29→31, `WritePipe` 30→32). This would have
   broken *all* bulk/interrupt transfers (fastboot, SDPS streaming).
2. **The Go `devRequest` struct had a spurious `_ uint16` pad** before `pData`,
   pushing `pData` to offset 16 and `wLenDone` to 24 (struct grew to 32 bytes).
   The SDK `IOUSBDevRequest` is 24 bytes with `pData@8`/`wLenDone@16` — `wLength`
   already ends 8-aligned, so no pad is needed. This would have corrupted every
   control transfer carrying data.

### The offsetof probe (compiler as ground truth)

Rather than count vtable slots by eye, ask the compiler. This C program includes
the real SDK headers and prints each method's vtable index, the request struct
layout, and the actual UUID bytes — authoritative, with the Command Line Tools
installed (no Xcode needed):

```c
#define IDX(t,m) (int)(offsetof(t,m)/sizeof(void*))
// IDX(IOUSBInterfaceInterface, ReadPipe), sizeof(IOUSBDevRequest),
// offsetof(IOUSBDevRequest, pData), CFUUIDGetUUIDBytes(kIOUSB...InterfaceID), ...
```

```sh
clang probe.c -o probe -framework IOKit -framework CoreFoundation && ./probe
```

Rerun this on any future SDK to confirm the base (unversioned) interface IDs
still match the constants in `iokit_darwin.go`.

## First on-device check

```sh
go build -o uuugo ./cmd/uuugo
./uuugo -lsusb          # known i.MX/fastboot devices only
./uuugo -lsusb -a       # ALL enumerated devices (validate IOKit property reads)
```

`-lsusb` exercises only the named IOKit/CoreFoundation functions (no COM vtable),
so it's the quickest signal that dlopen + property reads work. `-lsusb -a` lists
every device so you can confirm VID/PID/locationID match `system_profiler
SPUSBDataType` even without an i.MX board attached. (Both confirmed working.)

A second desk check validates the COM/`QueryInterface` path (the struct-by-value
CFUUIDBytes marshalling) without opening or perturbing any device:

```sh
go test -tags hwtest -run TestCOMQueryInterface ./internal/usb -v
```

Then try a transfer, e.g. against a board in fastboot mode:

```sh
sudo ./uuugo FB: getvar max-download-size
```

(USB device/interface claiming on macOS usually needs root, and for HID-class
devices the kernel HID driver may hold the interface — see "Known risks".)

## Verifying the SDK constants  (done — see `tools/iokit_probe`)

The COM glue depends on two sets of constants reconstructed from the IOKit
headers. Both have now been verified with the `offsetof` probe in
`tools/iokit_probe/` (run `clang probe.c -o probe -framework IOKit -framework
CoreFoundation && ./probe`). The headers shipped with the Command Line Tools
live at, e.g.:

- `…/SDKs/MacOSX.sdk/System/Library/Frameworks/IOKit.framework/Versions/A/Headers/usb/IOUSBLib.h`
- `…/SDKs/MacOSX.sdk/System/Library/Frameworks/IOKit.framework/Versions/A/Headers/IOCFPlugIn.h`

(Note: those headers are MacRoman-encoded — a stray `©` byte makes `grep` treat
them as binary, so use `grep -a`. The probe sidesteps this by compiling them.)

1. **CFUUID bytes** in `iokit_darwin.go` (`uuidIOCFPlugInInterfaceID`,
   `uuidIOUSBDeviceUserClientTypeID`, `uuidIOUSBDeviceInterfaceID`,
   `uuidIOUSBInterfaceUserClientTypeID`, `uuidIOUSBInterfaceInterfaceID`) — all
   match the SDK byte-for-byte. ✅

2. **Vtable indices** (`dev*`, `intf*`, `com*` consts) — the position of each
   function pointer in `IOUSBDeviceInterface` / `IOUSBInterfaceInterface` (after
   the 4 `IUnknown` slots). Device indices were already correct; the interface
   indices had a +2 error (now fixed). If a transfer ever returns a wild error
   or crashes, re-run the probe — an index is almost certainly off. ✅

The backend already uses the versioned interface IDs (`kIOUSBDeviceInterfaceID500`,
`kIOUSBInterfaceInterfaceID500`) and the `...TO` methods for timeouts and the
`*OpenSeize` opens; the probe also prints those UUIDs and the TO/seize indices so
they stay verifiable. The base IDs remain as a runtime fallback.

## Known risks / limitations

- **Claiming.** `USBDeviceOpen` / `USBInterfaceOpen` can fail with
  `kIOReturnExclusiveAccess` if a kernel driver owns the device (common for
  HID-class i.MX serial-download). The backend now retries automatically with the
  seize variants (`USBDeviceOpenSeize` / `USBInterfaceOpenSeize`) on that error,
  but seize still typically needs **root** — run with `sudo`. libuuu has the same
  macOS caveat.
- **Timeouts** are honored via the `...TO` variants (`DeviceRequestTO`,
  `ReadPipeTO`, `WritePipeTO`) when the 500 interface is available (always, on
  supported macOS); a timeout maps to `*usb.ErrTimeout` so the protocol retry
  logic engages. `timeout == 0` means block forever, matching the Linux path.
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
