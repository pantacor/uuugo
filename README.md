# uuugo — a native Go rewrite of NXP `uuu` (mfgtools)

`uuugo` is a from-scratch, **cgo-free** Go reimplementation of NXP's
[`mfgtools`](https://github.com/nxp-imx/mfgtools) *Universal Update Utility*
(`uuu`) and its core library `libuuu`. It flashes/boots i.MX SoCs over USB.

Nothing from `libuuu` is linked or used. Everything is native Go:

- **No `libuuu`** — the SDP/SDPS/fastboot protocol logic is reimplemented.
- **No `libusb`** — USB access goes straight to the Linux kernel **usbfs**
  (`/dev/bus/usb/*` ioctls) from pure Go using only the standard library.
- **No C compression/XML libraries** — archive/decompression uses the Go
  standard library (`archive/zip`, `archive/tar`, `compress/gzip`,
  `compress/bzip2`).

The only thing beyond the Go standard library is... nothing. `go.mod` has zero
external dependencies.

## What it does

Reproduces the common `uuu` flows:

| Command | Behaviour |
|---|---|
| `uuugo flash.bin` | auto-detect: boot/stream a bootloader (SDPS for i.MX8/8M/93/95, SDP for i.MX6/7/8MM/8MQ, SPL via SDPU/SDPV) |
| `uuugo -b emmc flash.bin [image]` | run a built-in burn script (emmc/emmc_all/sd/sd_all/spl/fat_write/nand/qspi/spi_nand/nvme_all) |
| `uuugo <script>` | run a `uuu_version`-style script |
| `uuugo SDPS: boot -f flash.bin` | run a single one-shot command |
| `uuugo -lsusb` | list attached devices known to uuugo |
| `uuugo -ls` | list built-in scripts |
| `uuugo -dry ...` | parse and print the command list without touching hardware |

Implemented protocols: **SDP** (i.MX6/7/8M ROM HID serial download), **SDPS**
(i.MX8/8M/8X/93/95 streaming), **SDPU/SDPV** (SPL serial download), and USB
**fastboot** (including Android sparse-image re-chunking to the device's
`max-download-size`).

## Layout

```
cmd/uuugo/                 CLI front-end (argv, auto-detect, progress)
internal/usb/              native usbfs transport (Device interface, ioctls,
                           sysfs enumeration, descriptor parsing, in-process
                           dummy Device for tests)
internal/proto/hidreport/  HID report framing (report-id chunking, 1024/1020)
internal/proto/sdp/        i.MX SDP + IVT/BootData/AHAB-container parsing + ROM table
internal/proto/sdps/       SDPS streaming (BLTC command-block-wrapper + stream)
internal/proto/fastboot/   fastboot transport + Android sparse split/build
internal/script/           command grammar, dispatch, run loop, built-in -b scripts
internal/config/           VID/PID/bcd -> protocol/chip device-match table
internal/imgfmt/           file loader (archive member + decompress)
internal/dummy/            device-side emulators (SDP ROM, SDPS ROM, fastboot)
internal/notify/           progress event fan-out
```

The central abstraction is `usb.Device` — a 5-method interface
(`ControlTransfer`, `BulkTransfer`, `Endpoints`, `Info`, `Close`). The real
implementation drives Linux usbfs; the test implementation (`usb.DummyDevice`)
drives an in-process `Emulator`. The protocol code is identical for both. On
Linux, a single `BulkTransfer` covers bulk *and* interrupt endpoints because the
kernel's `usb_bulk_msg` routes a `USBDEVFS_BULK` request by endpoint type.

## Testing — the dummy USB server

The protocols are tested against in-process **dummy servers that speak the real
USB wire protocol** at the transfer level — no hardware, no kernel usbfs, no
privileges. They run anywhere `go test` runs.

- `dummy.SDPRom` — an i.MX ROM HID device: validates SDP command reports
  (cmd LE, addr/count big-endian), the report-id-2 data phase, and the
  two-stage HAB+status ACK reads; asserts the dcd→write→jump sequence.
- `dummy.SDPSRom` — an SDPS streaming ROM: validates the optional BLTC CBW and
  the streamed image, including 1024 vs 1020 chunking and the EP1/NO_CMD/ROMAPI
  variants.
- `dummy.FastbootDev` — a fastboot device that reassembles (unsparses) flashed
  images so a sparse round-trip can be verified byte-for-byte.

```sh
go test ./...            # all unit + protocol + end-to-end tests
go test -race ./...      # same, with the race detector
```

The suite covers: SDP command marshaling (golden vectors), IVT search, full SDP
boot, AHAB container sizing, SDPS streaming (MX8QXP/MX815/MX95 variants),
fastboot transport, the sparse split/reassemble round-trip, the script
tokenizer/dispatch, built-in `-b` argument substitution, `CFG:` upsert, the
device-match table (incl. the SPL bcd-range carve), the hotplug run loop (with
injected enumeration), archive/decompress, descriptor parsing, and the usbfs
ioctl-number encoding (which also validates the kernel-ABI struct layouts).

### Real-USB validation

`internal/usb/hw_integration_test.go` (build tag `hwtest`) opens an actually
attached i.MX/fastboot device through the real usbfs path and verifies
descriptor read + endpoint discovery:

```sh
go test -tags hwtest -run TestRealDeviceOpen ./internal/usb -v
```

For a self-contained real-USB test with no silicon, load the kernel
`dummy_hcd` + `raw_gadget` modules and present the SDPS/fastboot descriptors
from a raw-gadget program; uuugo then enumerates and drives it through usbfs.
This needs `CAP_SYS_ADMIN` and the modules, so it is left as a manual harness.

## Build

```sh
go build ./cmd/uuugo      # produces ./uuugo
```

Requires Go 1.22+.

### Platforms

- **Linux** — fully native, cgo-free, zero external dependencies (usbfs).
- **macOS** *(on the `feature/macos-iokit` branch)* — a darwin backend that calls
  **IOKit at runtime via `dlopen`/`dlsym`** (using `ebitengine/purego`), so the
  build stays cgo-free and needs no Xcode SDK. It cross-compiles for `darwin/arm64`
  and `darwin/amd64`. All IOKit COM constants (CFUUIDs, vtable indices, the
  `IOUSBDevRequest` layout) are verified against the SDK by a compile-time
  `offsetof` probe ([`tools/iokit_probe`](tools/iokit_probe)). It captures the
  device from the kernel HID driver (`USBDeviceReEnumerate`, needs root) and runs
  transfers through the async pipe methods on a CFRunLoop — the
  [`notes/macos.md`](notes/macos.md) explains why. **Validated end-to-end on a
  real i.MX6ULL:** the full `SDP → SDPV → FB → FBK` chain runs (serial-download
  boot, fastboot, and the manufacturing `ucmd`/`download`/`ucp` flow), matching
  NXP `uuu`. The `purego` dependency is darwin-only and never linked into the
  Linux binary.

The protocol, script and test code is platform-independent and builds/tests
everywhere (the dummy-server tests need no USB at all).

## Status / not yet ported

Core boot/flash flows work. Deliberately deferred (clear errors where invoked):
`FB: flash -raw2sparse`, FFU images, `.bmap`, FAT `.sdcard` access, `.zst`
inputs, HTTP sources, `_ALL: if/sh/@`, daemon mode, and the SDP `rdmem/wrmem`
debug commands. These are additive and isolated to their packages.

Upstream reference: the latest `nxp-imx/mfgtools` is cloned alongside this
module (`../mfgtools`) purely as a specification reference; it is never built or
linked.
