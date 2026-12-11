#include <stdint.h>
#include <assert.h>
#include <stdio.h>
#include <string.h>
#define STATIC static
#define IN
#define OUT
#define CONST const
typedef uint8_t UINT8;
typedef uint32_t UINT32;
typedef uint64_t UINT64;
typedef unsigned long UINTN;
typedef int EFI_STATUS;
#define EFI_SUCCESS 0
#define EFI_UNSUPPORTED 1
#define EFI_COMPROMISED_DATA 2
#define EFI_NOT_FOUND 3
#define MAX_UINT64 UINT64_MAX
#include "VirtioGpuShmem.h"

static void put32(UINT8 *p, UINT32 value) {
  for (int i=0; i<4; ++i) p[i]=(UINT8)(value>>(8*i));
}
static void valid(UINT8 *p) {
  memset(p,0,256);
  p[0]=0xf4; p[1]=0x1a; p[2]=0x50; p[3]=0x10;
  p[6]=0x10; p[0x0b]=3; p[0x34]=0x40;
  p[0x40]=9; p[0x42]=24; p[0x43]=8; p[0x44]=4; p[0x45]=1;
  put32(p+0x20,0xc); put32(p+0x24,8);
  put32(p+0x40+20,1);
}
int main(void) {
  UINT8 p[256], bar=0; UINT64 base=0,length=0;
  valid(p);
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_SUCCESS);
  assert(bar==4 && base==0x800000000ULL && length==0x100000000ULL);
  valid(p);p[0x41]=0x40;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);p[0x41]=0x60;memcpy(p+0x60,p+0x40,24);p[0x61]=0;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);p[0x45]=0;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);p[0x20]=4;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);p[0x44]=5;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);p[0x48]=1;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);put32(p+0x20,0xc);put32(p+0x24,0xffffffff);put32(p+0x54,2);
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);p[0x34]=0xfc;p[0xfc]=9;p[0xff]=8;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);p[0x42]=16;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);p[0x0b]=2;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);p[0x34]=0;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_NOT_FOUND);
  valid(p);put32(p+0x1c,4);
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);p[0x34]=0x41;
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_COMPROMISED_DATA);
  valid(p);put32(p+0x50,1);put32(p+0x54,1);
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  valid(p);put32(p+0x20,0x1000000c);
  assert(VirtioGpuFindSharedBar(p,&bar,&base,&length)==EFI_UNSUPPORTED);
  puts("16 VirtIO shared BAR parser cases passed");
}
