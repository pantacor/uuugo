# iokit_probe — verify the macOS IOKit COM constants against the SDK

`iokit_darwin.go` reconstructs IOKit COM vtable indices, the `IOUSBDevRequest`
struct layout, and the plugin/interface CFUUIDs by hand. This probe checks them
against the real SDK headers using the compiler as ground truth (no eyeballing
vtable slots): it `#include`s `<IOKit/usb/IOUSBLib.h>` and prints each method's
index via `offsetof(iface, member)/sizeof(void*)`, the request-struct field
offsets, and the actual UUID bytes via `CFUUIDGetUUIDBytes`.

Needs only the Command Line Tools (no Xcode):

```sh
clang probe.c -o probe -framework IOKit -framework CoreFoundation
./probe
```

Cross-check the output against the constants in
`internal/usb/iokit_darwin.go` and the `devRequest` struct in
`internal/usb/device_darwin.go`. These are the *base* (unversioned)
`kIOUSBDeviceInterfaceID` / `kIOUSBInterfaceInterfaceID` layouts; rerun on a new
SDK if you ever bump to a versioned interface ID.

See `notes/macos.md` for the full validation status.
