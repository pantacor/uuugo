// Verify the IOKit COM constants used by internal/usb/*_darwin.go against the
// real SDK, using the compiler as ground truth (no eyeballing vtable slots):
// prints each method's vtable index via offsetof, the request-struct layouts,
// the plugin/interface UUID bytes, and the IOReturn codes we act on.
//
//   clang probe.c -o probe -framework IOKit -framework CoreFoundation && ./probe
//
// Cross-check the output against iokit_darwin.go (indices, UUIDs, IOReturn
// consts) and device_darwin.go (devRequest / devRequestTO layouts). Indices for
// the base (unversioned) interface IDs and the versioned ...ID500 supersets are
// both printed; the base methods sit at identical indices in both.
#include <stdio.h>
#include <stddef.h>
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOKitLib.h>
#include <IOKit/IOCFPlugIn.h>
#include <IOKit/usb/IOUSBLib.h>

#define IDX(type, member) (int)(offsetof(type, member) / sizeof(void *))

static void printuuid(const char *name, CFUUIDRef u) {
    CFUUIDBytes b = CFUUIDGetUUIDBytes(u);
    unsigned char *p = (unsigned char *)&b;
    printf("%-34s = {", name);
    for (int i = 0; i < 16; i++) printf("0x%02X%s", p[i], i < 15 ? ", " : "");
    printf("}\n");
}

int main(void) {
    printf("== IUnknown C guts ==\n");
    printf("QueryInterface=%d AddRef=%d Release=%d\n",
        IDX(IOUSBDeviceInterface, QueryInterface),
        IDX(IOUSBDeviceInterface, AddRef),
        IDX(IOUSBDeviceInterface, Release));

    printf("\n== IOUSBDeviceInterface500 indices (base + 500-only) ==\n");
    printf("USBDeviceOpen=%d USBDeviceClose=%d USBDeviceOpenSeize=%d\n",
        IDX(IOUSBDeviceInterface500, USBDeviceOpen),
        IDX(IOUSBDeviceInterface500, USBDeviceClose),
        IDX(IOUSBDeviceInterface500, USBDeviceOpenSeize));
    printf("GetConfigurationDescriptorPtr=%d SetConfiguration=%d ResetDevice=%d\n",
        IDX(IOUSBDeviceInterface500, GetConfigurationDescriptorPtr),
        IDX(IOUSBDeviceInterface500, SetConfiguration),
        IDX(IOUSBDeviceInterface500, ResetDevice));
    printf("DeviceRequest=%d DeviceRequestTO=%d CreateInterfaceIterator=%d\n",
        IDX(IOUSBDeviceInterface500, DeviceRequest),
        IDX(IOUSBDeviceInterface500, DeviceRequestTO),
        IDX(IOUSBDeviceInterface500, CreateInterfaceIterator));

    printf("\n== IOUSBInterfaceInterface500 indices (base + 500-only) ==\n");
    printf("USBInterfaceOpen=%d USBInterfaceClose=%d USBInterfaceOpenSeize=%d\n",
        IDX(IOUSBInterfaceInterface500, USBInterfaceOpen),
        IDX(IOUSBInterfaceInterface500, USBInterfaceClose),
        IDX(IOUSBInterfaceInterface500, USBInterfaceOpenSeize));
    printf("GetNumEndpoints=%d GetPipeProperties=%d ClearPipeStall=%d\n",
        IDX(IOUSBInterfaceInterface500, GetNumEndpoints),
        IDX(IOUSBInterfaceInterface500, GetPipeProperties),
        IDX(IOUSBInterfaceInterface500, ClearPipeStall));
    printf("ReadPipe=%d ReadPipeTO=%d WritePipe=%d WritePipeTO=%d\n",
        IDX(IOUSBInterfaceInterface500, ReadPipe),
        IDX(IOUSBInterfaceInterface500, ReadPipeTO),
        IDX(IOUSBInterfaceInterface500, WritePipe),
        IDX(IOUSBInterfaceInterface500, WritePipeTO));

    printf("\n== IOUSBDevRequest layout (devRequest) ==\n");
    printf("sizeof=%zu pData=%zu wLenDone=%zu\n",
        sizeof(IOUSBDevRequest),
        offsetof(IOUSBDevRequest, pData),
        offsetof(IOUSBDevRequest, wLenDone));

    printf("\n== IOUSBDevRequestTO layout (devRequestTO) ==\n");
    printf("sizeof=%zu pData=%zu wLenDone=%zu noDataTimeout=%zu completionTimeout=%zu\n",
        sizeof(IOUSBDevRequestTO),
        offsetof(IOUSBDevRequestTO, pData),
        offsetof(IOUSBDevRequestTO, wLenDone),
        offsetof(IOUSBDevRequestTO, noDataTimeout),
        offsetof(IOUSBDevRequestTO, completionTimeout));

    printf("\n== UUID bytes ==\n");
    printuuid("kIOCFPlugInInterfaceID",          kIOCFPlugInInterfaceID);
    printuuid("kIOUSBDeviceUserClientTypeID",    kIOUSBDeviceUserClientTypeID);
    printuuid("kIOUSBDeviceInterfaceID",         kIOUSBDeviceInterfaceID);
    printuuid("kIOUSBDeviceInterfaceID500",      kIOUSBDeviceInterfaceID500);
    printuuid("kIOUSBInterfaceUserClientTypeID", kIOUSBInterfaceUserClientTypeID);
    printuuid("kIOUSBInterfaceInterfaceID",      kIOUSBInterfaceInterfaceID);
    printuuid("kIOUSBInterfaceInterfaceID500",   kIOUSBInterfaceInterfaceID500);

    printf("\n== IOReturn constants ==\n");
    printf("kIOReturnSuccess=0x%x kIOReturnExclusiveAccess=0x%x kIOReturnTimeout=0x%x\n",
        kIOReturnSuccess, kIOReturnExclusiveAccess, kIOReturnTimeout);
    printf("kIOUSBTransactionTimeout=0x%x kIOUSBPipeStalled=0x%x\n",
        kIOUSBTransactionTimeout, kIOUSBPipeStalled);
    return 0;
}
