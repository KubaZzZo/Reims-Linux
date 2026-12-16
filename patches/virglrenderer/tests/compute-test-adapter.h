/* SPDX-License-Identifier: MIT */
static struct vrend_sub_context sub;
static unsigned hits, generations;
static void finish_compute(void) {
  GLuint id = sub.reims_program;
  CHECK(id && glIsProgram(id));
  reims_compute_fini(&sub);
  CHECK(!sub.reims_program && !glIsProgram(id));
  reims_compute_fini(&sub);
  ++generations;
  printf("compute lifecycle generation=%u hits=%u\n", generations, hits);
}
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
  struct vrend_context ctx = {.sub = &sub};
  struct vrend_blit_info i = {
      .needs_swizzle = true,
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
  if (!flip) {
    i.b.src.box.y = sy;
    i.b.src.box.height = rh;
    CHECK(reims_xrgb_static(&ctx, &src, &dst, &i) == XRGB_BOX);
    return;
  }
  CHECK(reims_xrgb_static(&ctx, &src, &dst, &i) == XRGB_OK);
  if (!hits) {
    struct saved before = snapshot();
    src.base.width0++;
    CHECK(!reims_compute_blit(&sub, &src, &dst, &i));
    src.base.width0--;
    same_state(before);
    glBindImageTexture(1, dt, 0, GL_FALSE, 0, GL_READ_ONLY, GL_RGBA8);
    struct saved busy = snapshot();
    CHECK(!reims_compute_blit(&sub, &src, &dst, &i));
    same_state(busy);
    glBindImageTexture(1, 0, before.images[1][1], before.images[1][2],
                       before.images[1][3], before.images[1][4], before.images[1][5]);
    if (has_feature(feat_pipeline_statistics_query)) {
      GLuint q;
      glGenQueries(1, &q);
      glBeginQuery(GL_COMPUTE_SHADER_INVOCATIONS_ARB, q);
      CHECK(!reims_compute_blit(&sub, &src, &dst, &i));
      glEndQuery(GL_COMPUTE_SHADER_INVOCATIONS_ARB);
      glDeleteQueries(1, &q);
    }
    CHECK(!sub.reims_program && glGetError() == GL_NO_ERROR);
    same_state(before);
  }
  GLuint prev = sub.reims_program;
  CHECK(reims_compute_blit(&sub, &src, &dst, &i));
  CHECK(sub.reims_program && (!prev || prev == sub.reims_program));
  if (++hits % 32 == 0)
    finish_compute();
}
