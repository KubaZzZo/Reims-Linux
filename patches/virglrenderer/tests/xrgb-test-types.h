/* SPDX-License-Identifier: MIT
 * Minimal type/capability seam. Eligibility and GL commands are extracted.
 */
#include <stdatomic.h>
#define VREND_STORAGE_GUEST_MEMORY 1u
#define VREND_STORAGE_GL_TEXTURE 2u
#define VREND_STORAGE_GL_IMMUTABLE 64u
#define PIPE_TEXTURE_2D 2
#define VIRGL_FORMAT_B8G8R8X8_UNORM 2
#define VIRGL_FORMAT_R8G8B8A8_UNORM 67
#define VIRGL_FORMAT_R8G8B8A8_SRGB 104
#define PIPE_SWIZZLE_X 0
#define PIPE_SWIZZLE_Y 1
#define PIPE_SWIZZLE_Z 2
#define PIPE_SWIZZLE_1 5
#define VIRGL_TEXTURE_NEED_SWIZZLE 1u
#define PIPE_MASK_RGBA 15
#define PIPE_TEX_FILTER_NEAREST 0
#define PIPE_TEX_FILTER_LINEAR 1
#define feat_viewport_array 1
struct pipe_box {
  int x, y, z, width, height, depth;
};
struct pipe_blit_info {
  struct {
    unsigned level;
    struct pipe_box box;
    unsigned format;
  } dst, src;
  unsigned mask, filter;
  bool scissor_enable, alpha_blend, render_condition_enable;
  struct { unsigned minx, miny, maxx, maxy; } scissor;
};
struct vrend_blit_info {
  struct pipe_blit_info b;
  GLuint src_view, dst_view;
  int swizzle[4];
  int src_y1, src_y2, dst_y1, dst_y2;
  GLenum gl_filter;
  bool needs_manual_srgb_decode, needs_manual_srgb_encode;
  bool needs_swizzle, can_fbo_blit, has_srgb_write_control, has_texture_srgb_decode;
  unsigned reims_reject;
};
struct vrend_resource {
  struct {
    unsigned target, format, width0, height0, depth0, array_size, last_level,
        nr_samples;
  } base;
  GLuint gl_id, target, rbo_id;
  uint32_t storage_bits;
  bool y_0_top, is_imported;
  void *egl_image, *gbm_bo, *memobj, *d3d_tex2d;
};
#ifdef REIMS_XRGB_COMPUTE
struct vrend_sub_context {
  GLuint reims_program, cond_render_q_id, cond_render_gl_mode;
  void *current_so, *gl_context;
  int sub_ctx_id;
};
struct vrend_context {
  struct vrend_sub_context *sub;
  int ctx_id;
};
struct vrend_format_table {
  GLenum internalformat, glformat, gltype;
  int swizzle[4];
  unsigned flags;
};
static struct vrend_format_table tex_conv_table[105] = {
    [VIRGL_FORMAT_B8G8R8X8_UNORM] = {GL_RGBA8, GL_BGRA, GL_UNSIGNED_BYTE,
                                      {0, 1, 2, 5}, VIRGL_TEXTURE_NEED_SWIZZLE},
    [VIRGL_FORMAT_R8G8B8A8_UNORM] = {GL_RGBA8, GL_RGBA, GL_UNSIGNED_BYTE,
                                     {255, 255, 255, 255}, 0},
    [VIRGL_FORMAT_R8G8B8A8_SRGB] = {GL_SRGB8_ALPHA8, GL_RGBA, GL_UNSIGNED_BYTE,
                                    {255, 255, 255, 255}, 0}};
static struct {
  bool use_gles;
  int gl_major_ver, gl_minor_ver;
} vrend_state = {false, 4, 5};
#else
struct sub_context {
  GLuint xrgb_blit_fb_ids[2], cond_render_q_id, cond_render_gl_mode;
};
struct vrend_context {
  struct sub_context *sub;
};
struct vrend_format_table {
  GLenum internalformat;
  int swizzle[4];
  unsigned flags;
};
static const struct vrend_format_table formats[] = {
    {GL_RGBA8, {0, 1, 2, 5}, VIRGL_TEXTURE_NEED_SWIZZLE},
    {GL_RGBA8, {255, 255, 255, 255}, 0}};
static struct {
  bool use_gles;
} vrend_state;
static bool has_feature(int f) { return f == feat_viewport_array; }
static GLenum
vrend_resource_get_internal_format_override(struct vrend_resource *r) {
  (void)r;
  return GL_NONE;
}
static const struct vrend_format_table *
vrend_get_format_table_entry(unsigned f) {
  return &formats[f == VIRGL_FORMAT_B8G8R8X8_UNORM ? 0 : 1];
}
static bool vrend_blit_needs_redblue_swizzle(struct vrend_resource *s,
                                             struct vrend_resource *d,
                                             const struct pipe_blit_info *i) {
  (void)s;
  (void)d;
  (void)i;
  return false;
}
#endif
