/* SPDX-License-Identifier: MIT */
static void production_blit(GLuint st, GLuint dt, GLuint base, int w, int h,
                            int dw, int dh, int sx, int sy, int dx, int dy,
                            int rw, int rh, bool flip, GLenum filter,
                            bool view) {
  struct vrend_resource src = {.base = {PIPE_TEXTURE_2D,
                                        VIRGL_FORMAT_B8G8R8X8_UNORM,
                                        (unsigned)w, (unsigned)h, 1, 1, 0, 0},
                               .gl_id = st,
                               .target = GL_TEXTURE_2D,
                               .storage_bits = 0x43};
  struct vrend_resource dst = {
      .base = {PIPE_TEXTURE_2D,
               view ? VIRGL_FORMAT_R8G8B8A8_SRGB : VIRGL_FORMAT_R8G8B8A8_UNORM,
               (unsigned)dw, (unsigned)dh, 1, 1, 0, 0},
      .gl_id = base,
      .target = GL_TEXTURE_2D,
      .storage_bits = 0x43};
  struct sub_context sub = {0};
  struct vrend_context ctx = {&sub};
  struct vrend_blit_info i = {
      .src_view = st,
      .dst_view = dt,
      .swizzle = {0, 1, 2, 3},
      .src_y1 = sy,
      .src_y2 = sy + rh,
      .dst_y1 = dy + rh,
      .dst_y2 = dy,
      .gl_filter = filter,
      .b = {.src = {.box = {sx, sy + rh, 0, rw, -rh, 1},
                    .format = VIRGL_FORMAT_B8G8R8X8_UNORM},
            .dst = {.box = {dx, dy, 0, rw, rh, 1},
                    .format = VIRGL_FORMAT_R8G8B8A8_UNORM},
            .mask = PIPE_MASK_RGBA,
            .filter = filter == GL_LINEAR ? PIPE_TEX_FILTER_LINEAR
                                          : PIPE_TEX_FILTER_NEAREST}};
  CHECK(_putenv_s("REIMS_XRGB_BLIT", "1") == 0);
  if (!flip) {
    /* Nonflipped boxes must be rejected by this deliberately narrow fast path.
     */
    i.b.src.box.y = sy;
    i.b.src.box.height = rh;
    struct saved before = snapshot();
    CHECK(!vrend_renderer_try_xrgb_blit(&ctx, &src, &dst, &i));
    same_state(before);
    /* Pixel execution below uses the actual supported orientation only. */
    return;
  }
  static bool rejection_checked;
  if (!rejection_checked) {
    struct vrend_resource original_src = src, original_dst = dst;
    struct vrend_blit_info original = i;
    struct saved before = snapshot();
#define REJECT(change)                                                         \
  do {                                                                         \
    change;                                                                    \
    CHECK(!vrend_renderer_try_xrgb_blit(&ctx, &src, &dst, &i));                \
    same_state(before);                                                        \
    CHECK(glGetError() == GL_NO_ERROR);                                        \
    src = original_src;                                                        \
    dst = original_dst;                                                        \
    i = original;                                                              \
  } while (0)
    CHECK(_putenv_s("REIMS_XRGB_BLIT", "0") == 0);
    REJECT((void)0);
    CHECK(_putenv_s("REIMS_XRGB_BLIT", "1") == 0);
    REJECT(i.b.alpha_blend = true);
    REJECT(i.b.scissor_enable = true);
    REJECT(i.b.mask = 7);
    REJECT(i.b.src.level = 1);
    REJECT(i.b.src.box.width--);
    REJECT(i.b.dst.box.x = -1);
    REJECT(i.b.src.box.y = h + 1);
    REJECT(i.needs_manual_srgb_encode = true);
    REJECT(i.swizzle[0] = 2);
    REJECT(src.is_imported = true);
    REJECT(src.y_0_top = true);
    REJECT(src.base.nr_samples = 4);
    REJECT(src.base.array_size = 2);
    REJECT(dst.gl_id = src.gl_id);
#undef REJECT
    rejection_checked = true;
  }
  CHECK(vrend_renderer_try_xrgb_blit(&ctx, &src, &dst, &i));
  glDeleteFramebuffers(2, sub.xrgb_blit_fb_ids);
}
