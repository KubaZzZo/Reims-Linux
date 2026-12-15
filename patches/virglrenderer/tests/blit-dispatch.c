/* SPDX-License-Identifier: MIT
 * No GL headers or library. Production dispatch is included below, with a
 * deterministic clock and counters at the render/sync/temporary view seams.
 */
#include <assert.h>
#include <stdio.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#define WIN32 1
#define REIMS_XRGB_COMPUTE 1
#define REIMS_BLIT_DIAGNOSTICS 1
typedef unsigned GLuint, GLenum;
enum virgl_formats { FORMAT_NONE = 0 };
enum { GL_RGBA8 = 1, GL_RGBA, GL_BGRA, GL_UNSIGNED_BYTE, GL_SRGB8_ALPHA8,
       GL_TEXTURE_2D, GL_NEAREST, GL_LINEAR, GL_SCALED_RESOLVE_NICEST_EXT };
#include "xrgb-test-types.h"
#ifdef DIAGNOSTICS_ONLY
#undef REIMS_XRGB_COMPUTE
#endif
#define _WIN32 1
typedef struct { long long QuadPart; } LARGE_INTEGER;
static unsigned long long now = 10;
static unsigned ticks, attempts, fbos, fallbacks, syncs, deletes, elapsed;
static bool allow;
static int QueryPerformanceCounter(LARGE_INTEGER *p) {
  ++ticks;
  p->QuadPart = now;
  return 1;
}
static int QueryPerformanceFrequency(LARGE_INTEGER *p) { p->QuadPart = 1000; return 1; }
#define GetCurrentThreadId() 7u
#define VREND_DEBUG(flag, ctx, ...) ((void)(ctx))
#define has_feature(f) true
#define vrend_resource_supports_view(r, f) true
#define vrend_resource_get_internal_format_override(r) 0u
#define util_format_name(f) "fmt"
#define vrend_get_format_table_entry(f) (&tex_conv_table[(f)])
#define vrend_blit_needs_redblue_swizzle(s,d,i) false
#define vrend_resource_needs_srgb_decode(r,f) false
#define vrend_resource_needs_srgb_encode(r,f) false
#define vrend_format_can_render(f) true
#define vrend_format_is_ds(f) false
#define has_bit(a,b) false
#define PIPE_MASK_Z 16
#define PIPE_MASK_S 32
#define PIPE_FORMAT_S8_UINT_Z24_UNORM 101
#define PIPE_FORMAT_Z24X8_UNORM 102
#define VIRGL_FORMAT_R8G8B8X8_UNORM 103
#define convert_mag_filter(f) ((f) ? GL_LINEAR : GL_NEAREST)
#define vrend_blit_needs_swizzle(a,b) ((a) != (b))
#define vrend_make_view(r,f) 56u
#define glDeleteTextures(n,p) do { assert((n)==1 && *(p)==56); ++deletes; } while(0)
#define vrend_renderer_blit_fbo(c,s,d,i) do { ++fbos; now += elapsed; } while(0)
#define vrend_renderer_blit_gl(c,s,d,i) (++fallbacks)
#define vrend_sync_make_current(c) do { ++syncs; now += elapsed; } while(0)
#define reims_compute_blit(c,s,d,i) (++attempts, allow)
#include "dispatch.inc"

int main(int argc, char **argv) {
  assert(argc == 2);
  struct vrend_sub_context sub = {0};
  struct vrend_context ctx = {.sub=&sub};
  struct vrend_resource src = {.base={PIPE_TEXTURE_2D,2,1920,1080,1,1,0,0},
    .target=GL_TEXTURE_2D, .gl_id=7, .storage_bits=0x43};
  struct vrend_resource dst = src;
  dst.base.format=104;
  dst.gl_id=22;
  struct pipe_blit_info b = {.src={0,{0,1080,0,1920,-194,1},2},
    .dst={0,{0,0,0,1920,194,1},67}, .mask=15, .filter=1, .render_condition_enable=true};
  struct vrend_blit_info i = {.b=b, .src_view=7, .dst_view=56, .swizzle={0,1,2,3}};
  vrend_renderer_prepare_blit_extra_info(&ctx,&src,&dst,&i);
  assert(reims_xrgb_static(&ctx,&src,&dst,&i)==XRGB_OK);
  unsigned rejected=0;
#define REJECT(field,value,reason) do { __typeof__(field) old=(field); (field)=(value); \
  assert(reims_xrgb_static(&ctx,&src,&dst,&i)==XRGB_##reason); (field)=old; ++rejected; } while(0)
  REJECT(vrend_state.use_gles,true,PROFILE);
  REJECT(vrend_state.gl_minor_ver,4,PROFILE);
  REJECT(src.storage_bits,3,STORAGE);
  REJECT(dst.storage_bits,0x47,STORAGE);
  REJECT(src.gl_id,0,STORAGE);
  REJECT(src.base.width0,UINT32_MAX,STORAGE);
  REJECT(dst.base.height0,0,STORAGE);
  REJECT(dst.target,0,STORAGE);
  REJECT(dst.base.target,0,STORAGE);
  REJECT(dst.base.depth0,2,STORAGE);
  REJECT(src.base.array_size,2,STORAGE);
  REJECT(src.base.last_level,1,STORAGE);
  REJECT(src.base.nr_samples,1,STORAGE);
  REJECT(src.y_0_top,true,STORAGE);
  REJECT(dst.is_imported,true,STORAGE);
  REJECT(dst.egl_image,&src,STORAGE);
  REJECT(dst.d3d_tex2d,&src,STORAGE);
  REJECT(src.gbm_bo,&src,STORAGE);
  REJECT(src.memobj,&src,STORAGE);
  REJECT(dst.rbo_id,1,STORAGE);
  REJECT(src.base.format,UINT32_MAX,FORMAT);
  REJECT(i.b.dst.format,UINT32_MAX,FORMAT);
  REJECT(i.b.src.format,67,FORMAT);
  REJECT(dst.base.format,2,FORMAT);
  REJECT(i.dst_view,22,VIEW);
  REJECT(i.dst_view,7,VIEW);
  REJECT(i.dst_view,0,VIEW);
  REJECT(i.src_view,56,VIEW);
  REJECT(dst.gl_id,7,VIEW);
  REJECT(tex_conv_table[2].glformat,GL_RGBA,CONVERSION);
  REJECT(tex_conv_table[2].swizzle[3],3,CONVERSION);
  REJECT(tex_conv_table[104].internalformat,GL_RGBA8,CONVERSION);
  REJECT(tex_conv_table[67].flags,1,CONVERSION);
  REJECT(i.needs_swizzle,false,CONVERSION);
  REJECT(i.can_fbo_blit,true,CONVERSION);
  REJECT(i.needs_manual_srgb_decode,true,CONVERSION);
  REJECT(i.needs_manual_srgb_encode,true,CONVERSION);
  REJECT(i.swizzle[0],2,CONVERSION);
  REJECT(i.b.src.level,1,STATE);
  REJECT(i.b.dst.level,1,STATE);
  REJECT(i.b.mask,7,STATE);
  REJECT(i.b.scissor_enable,true,STATE);
  REJECT(i.b.alpha_blend,true,STATE);
  REJECT(sub.cond_render_q_id,1,STATE);
  REJECT(sub.cond_render_gl_mode,1,STATE);
  REJECT(sub.current_so,&dst,STATE);
  REJECT(i.gl_filter,GL_NEAREST,STATE);
  REJECT(i.b.filter,2,STATE);
  REJECT(i.b.src.box.x,INT32_MAX,BOX);
  REJECT(i.b.dst.box.y,INT32_MAX,BOX);
  REJECT(i.b.src.box.height,INT32_MIN,BOX);
  REJECT(i.b.src.box.y,193,BOX);
  REJECT(i.b.dst.box.width,1919,BOX);
  REJECT(i.b.src.box.depth,2,BOX);
  REJECT(i.b.dst.box.z,1,BOX);
  REJECT(i.src_y1,885,ENDPOINTS);
  REJECT(i.src_y2,1079,ENDPOINTS);
  REJECT(i.dst_y1,193,ENDPOINTS);
  REJECT(i.dst_y2,1,ENDPOINTS);
  assert(!ticks && !attempts && !deletes);
  for (int n=0; n<6; ++n) {
    elapsed=n==5 ? 100 : 99;
    vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  }
  assert(fallbacks==6 && syncs==6 && deletes==6 && !attempts);
  dst.base.format=67;
  b.src.box.height=-44;
  b.dst.box.height=44;
  b.filter=0;
  assert(!setenv("REIMS_XRGB_COMPUTE","true",1));
  vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  assert(!attempts && syncs==7);
  assert(!setenv("REIMS_XRGB_COMPUTE","1",1));
  vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  assert(syncs==8);
  allow=true;
  vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  src.base.format=b.src.format=67;
  vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  assert(fbos==1 && syncs==fallbacks && deletes==6);
#ifdef DIAGNOSTICS_ONLY
  assert(!attempts && syncs==9);
#else
  assert(attempts==2 && syncs==8);
#endif
  elapsed=0;
  for (unsigned n=10; n<65538; ++n)
    vrend_renderer_blit_int(&ctx,&src,&dst,&b);
  assert(ticks==(!strcmp(argv[1],"on") ? 2*65536 : 0));
  printf("rejections=%u syncs=%u view_deletes=%u attempts=%u ticks=%u\n",
         rejected,syncs,deletes,attempts,ticks);
}
