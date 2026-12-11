/* Compile the actual patched DXE source against controlled protocol doubles.
 * SPDX-License-Identifier: BSD-2-Clause-Patent
 */
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#define _QEMU_H_
#define STATIC static
#define IN
#define OUT
#define CONST const
#define VOID void
#define TRUE 1
#define FALSE 0
#define EFI_SUCCESS 0
#define EFI_UNSUPPORTED 1
#define EFI_COMPROMISED_DATA 2
#define EFI_NOT_FOUND 3
#define EFI_DEVICE_ERROR 4
#define EFI_ERROR(s) ((s) != EFI_SUCCESS)
#define MAX_UINT64 UINT64_MAX
#define EFI_MEMORY_UC 1ULL
#define EFI_MEMORY_WB 8ULL
#define EFI_MEMORY_RUNTIME (1ULL << 63)
#define EFI_CACHE_ATTRIBUTE_MASK 0x1fULL
#define ACPI_ADDRESS_SPACE_DESCRIPTOR 0x8a
#define ACPI_ADDRESS_SPACE_TYPE_MEM 0
#define EFI_ACPI_MEMORY_RESOURCE_SPECIFIC_FLAG_CACHEABLE_PREFETCHABLE 6
#define EfiPciIoWidthUint8 0
#define EfiGcdMemoryTypeMemoryMappedIo 3
#define DEBUG_INFO 0
#define DEBUG_ERROR 1
#define DEBUG(x) do { } while (0)
typedef uint8_t UINT8;
typedef uint16_t UINT16;
typedef uint32_t UINT32;
typedef uint64_t UINT64;
typedef size_t UINTN;
typedef char CHAR8;
typedef int BOOLEAN;
typedef int EFI_STATUS;
typedef int FIRMWARE_CONFIG_ITEM;
typedef struct {
  UINT8 Desc;
  UINT16 Len;
  UINT8 ResType, GenFlag, SpecificFlag;
  UINT64 AddrSpaceGranularity, AddrRangeMin, AddrRangeMax, AddrTranslationOffset, AddrLen;
} EFI_ACPI_ADDRESS_SPACE_DESCRIPTOR;
typedef struct {
  UINT64 BaseAddress, Length, Capabilities, Attributes;
  int GcdMemoryType;
} EFI_GCD_MEMORY_SPACE_DESCRIPTOR;
typedef struct EFI_PCI_IO_PROTOCOL EFI_PCI_IO_PROTOCOL;
struct EFI_PCI_IO_PROTOCOL {
  struct { EFI_STATUS (*Read)(EFI_PCI_IO_PROTOCOL *, int, UINTN, UINTN, VOID *); } Pci;
  EFI_STATUS (*GetBarAttributes)(EFI_PCI_IO_PROTOCOL *, UINT8, UINT64 *, VOID **);
};
typedef struct {
  EFI_STATUS (*GetMemorySpaceDescriptor)(UINT64, EFI_GCD_MEMORY_SPACE_DESCRIPTOR *);
  EFI_STATUS (*SetMemorySpaceCapabilities)(UINT64, UINT64, UINT64);
  EFI_STATUS (*SetMemorySpaceAttributes)(UINT64, UINT64, UINT64);
} SERVICES;
static SERVICES *gDS;
static EFI_STATUS QemuFwCfgFindFile(const char *, FIRMWARE_CONFIG_ITEM *, UINTN *);
static void QemuFwCfgSelectItem(FIRMWARE_CONFIG_ITEM);
static UINT8 QemuFwCfgRead8(void);
static void FreePool(VOID *);
#include "VirtioGpuShmem.c"

static UINT8 config[256], enabled;
static UINTN switch_size;
static EFI_STATUS find_status, read_status, gcd_status, cap_status, attr_status, restore_status;
static int resource_index, allocations, reads, gets, cap_calls, attr_calls, fail_restore_cap;
static EFI_ACPI_ADDRESS_SPACE_DESCRIPTOR resource;
static EFI_GCD_MEMORY_SPACE_DESCRIPTOR gcd;
static UINT64 hardware_attributes, current_capabilities;
static const UINT64 base = 0x800000000ULL, length = 0x100000000ULL;
static void put32(UINT8 *p, UINT32 v) {
  for (int i = 0; i < 4; i++) p[i] = (UINT8)(v >> (i * 8));
}
static EFI_STATUS QemuFwCfgFindFile(const char *name, FIRMWARE_CONFIG_ITEM *item, UINTN *size) {
  assert(!strcmp(name, "opt/reims/virtio-gpu-shmem-cache"));
  *item = 7; *size = switch_size; return find_status;
}
static void QemuFwCfgSelectItem(FIRMWARE_CONFIG_ITEM item) { assert(item == 7); }
static UINT8 QemuFwCfgRead8(void) { return enabled; }
static void FreePool(VOID *p) { assert(p); allocations--; free(p); }
static EFI_STATUS read_pci(EFI_PCI_IO_PROTOCOL *p, int width, UINTN offset, UINTN size, VOID *out) {
  (void)p; assert(width == EfiPciIoWidthUint8 && offset == 0 && size == 256);
  reads++; memcpy(out, config, size); return read_status;
}
static EFI_STATUS get_bar(EFI_PCI_IO_PROTOCOL *p, UINT8 index, UINT64 *supports, VOID **out) {
  (void)p; assert(!supports && index < 6); gets++;
  if (index != resource_index) return EFI_UNSUPPORTED;
  *out = malloc(sizeof(resource)); assert(*out); allocations++;
  memcpy(*out, &resource, sizeof(resource)); return EFI_SUCCESS;
}
static EFI_STATUS get_gcd(UINT64 address, EFI_GCD_MEMORY_SPACE_DESCRIPTOR *out) {
  assert(address == base); *out = gcd; return gcd_status;
}
static EFI_STATUS set_cap(UINT64 address, UINT64 size, UINT64 value) {
  assert(address == base && size == length);
  cap_calls++;
  if (cap_calls == 1 && cap_status) return cap_status;
  if (cap_calls > 1 && fail_restore_cap) return EFI_DEVICE_ERROR;
  current_capabilities = value; return EFI_SUCCESS;
}
static EFI_STATUS set_attr(UINT64 address, UINT64 size, UINT64 value) {
  assert(address == base && size == length);
  assert(current_capabilities & EFI_MEMORY_WB); /* capability retained until rollback */
  attr_calls++;
  if (attr_calls > 1 && restore_status) return restore_status;
  hardware_attributes = value; /* model failure after CpuDxe changed MTRRs */
  return attr_calls == 1 ? attr_status : EFI_SUCCESS;
}
static EFI_PCI_IO_PROTOCOL pci = {{read_pci}, get_bar};
static SERVICES services = {get_gcd, set_cap, set_attr};
static void reset(void) {
  assert(allocations == 0);
  memset(config, 0, sizeof(config));
  config[0]=0xf4; config[1]=0x1a; config[2]=0x50; config[3]=0x10;
  config[6]=0x10; config[0x0b]=3; config[0x34]=0x40;
  config[0x40]=9; config[0x42]=24; config[0x43]=8; config[0x44]=4; config[0x45]=1;
  put32(config+0x18, 0xc); put32(config+0x1c,9); /* BAR2 consumes BAR3 */
  put32(config+0x20, 0xc); put32(config+0x24,8); put32(config+0x54,1);
  enabled='1'; switch_size=1; find_status=read_status=gcd_status=0;
  cap_status=attr_status=restore_status=fail_restore_cap=0;
  reads=gets=cap_calls=attr_calls=0; resource_index=3;
  resource=(EFI_ACPI_ADDRESS_SPACE_DESCRIPTOR){.Desc=0x8a,.Len=sizeof(resource)-3,
    .ResType=0,.SpecificFlag=6,.AddrRangeMin=base,.AddrLen=length};
  gcd=(EFI_GCD_MEMORY_SPACE_DESCRIPTOR){.BaseAddress=base,.Length=length+0x100000,
    .Capabilities=EFI_MEMORY_UC|EFI_MEMORY_RUNTIME,.Attributes=EFI_MEMORY_UC|EFI_MEMORY_RUNTIME,
    .GcdMemoryType=3};
  hardware_attributes=gcd.Attributes; current_capabilities=gcd.Capabilities; gDS=&services;
}
static void run(void) { QemuVideoConfigureSharedCache(&pci); assert(allocations==0); }
static void no_writes(void) { run(); assert(!cap_calls && !attr_calls); }
int main(void) {
  reset(); find_status=EFI_NOT_FOUND; no_writes(); assert(!reads);
  reset(); enabled='0'; no_writes(); assert(!reads);
  reset(); switch_size=2; no_writes(); assert(!reads);
  reset(); read_status=EFI_DEVICE_ERROR; no_writes();
  reset(); config[0]=0; no_writes();
  reset(); resource_index=-1; no_writes(); assert(gets==6);
  reset(); resource.AddrLen--; no_writes();
  reset(); resource.AddrRangeMin++; no_writes();
  reset(); resource.AddrTranslationOffset=1; no_writes();
  reset(); resource.SpecificFlag=0; no_writes();
  reset(); resource.ResType=1; no_writes();
  reset(); resource.Len=0; no_writes();
  reset(); gcd_status=EFI_DEVICE_ERROR; no_writes();
  reset(); gcd.GcdMemoryType=0; no_writes();
  reset(); gcd.BaseAddress++; no_writes();
  reset(); gcd.Length=length-1; no_writes();
  reset(); gcd.Length=MAX_UINT64; no_writes();
  reset(); cap_status=EFI_DEVICE_ERROR; run(); assert(cap_calls==1 && !attr_calls);
  reset(); run(); /* PCI BAR4 must match the packed resource index3 */
  assert(gets==4 && cap_calls==1 && attr_calls==1);
  assert(hardware_attributes==(EFI_MEMORY_RUNTIME|EFI_MEMORY_WB));
  assert(current_capabilities==(gcd.Capabilities|EFI_MEMORY_WB));
  reset(); resource_index=4; run(); assert(gets==5 && attr_calls==1);
  reset(); attr_status=EFI_DEVICE_ERROR; run();
  assert(attr_calls==2 && cap_calls==2 && hardware_attributes==gcd.Attributes);
  assert(current_capabilities==gcd.Capabilities);
  reset(); attr_status=restore_status=EFI_DEVICE_ERROR; run();
  assert(attr_calls==2 && cap_calls==1 && (current_capabilities&EFI_MEMORY_WB));
  reset(); attr_status=EFI_DEVICE_ERROR; fail_restore_cap=1; run();
  assert(attr_calls==2 && cap_calls==2 && hardware_attributes==gcd.Attributes);
  puts("23 cache policy cases passed (actual DXE source, packed BAR and partial failure rollback)");
}
