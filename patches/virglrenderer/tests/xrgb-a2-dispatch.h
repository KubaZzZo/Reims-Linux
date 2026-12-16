/* SPDX-License-Identifier: MIT
 * Native integration fixture. Use the actual dispatcher, format registration,
 * shared-context blitter, trace writer and subcontext destructor. */
static HDC test_dc;
static HGLRC owner;
static struct vrend_context test_ctx;
#ifdef REIMS_XRGB_COMPUTE
static GLuint program_id;
static unsigned switches, hits, fallbacks;
#else
static GLuint private_ids[2];
#endif
static enum {
  UNSET_GATE, OFF_PASS, UNSET_REJECT, OFF_REJECT, ON_REJECT, BAD_FORMAT,
#ifdef REIMS_XRGB_COMPUTE
  BUSY_IMAGE, HIT, BUSY_SECOND
#else
  FIRST_HIT, BAD_READ, BAD_DRAW, HIT
#endif
} mode;

static virgl_gl_context create_context(int scanout, struct virgl_gl_ctx_param *params) {
  (void)scanout;
  if (!params->shared)
    return owner;
  HGLRC shared = wglCreateContext(test_dc);
  CHECK(shared && wglShareLists(owner, shared));
  return shared;
}
static int make_current(virgl_gl_context rc) {
  CHECK(glGetError() == GL_NO_ERROR);
  CHECK(wglMakeCurrent(test_dc, rc));
#ifdef REIMS_XRGB_COMPUTE
  ++switches;
#endif
  return 0;
}
static void destroy_context(virgl_gl_context rc) {
  if (rc == owner) {
    CHECK(wglGetCurrentContext() == owner);
#ifdef REIMS_XRGB_COMPUTE
    CHECK(program_id && !glIsProgram(program_id));
#else
    for (unsigned j = 0; j < 2; j++)
      CHECK(private_ids[j] && !glIsFramebuffer(private_ids[j]));
#endif
  } else {
    CHECK(wglDeleteContext(rc));
  }
}
static void dispatch_init(HDC dc, HGLRC rc) {
  static const struct vrend_if_cbs callbacks = {
      .create_gl_context = create_context, .make_current = make_current,
      .destroy_gl_context = destroy_context};
  test_dc = dc;
  owner = rc;
  vrend_clicbs = &callbacks;
  int version = epoxy_gl_version();
  vrend_state.gl_major_ver = version / 10;
  vrend_state.gl_minor_ver = version % 10;
  init_features(version, 0);
  vrend_build_format_list_common();
  vrend_build_format_list_gl();
  vrend_check_texture_storage(tex_conv_table);
  CHECK(glGetError() == GL_NO_ERROR);
  list_inithead(&test_ctx.sub_ctxs);
  vrend_renderer_create_sub_ctx(&test_ctx, 0);
  test_ctx.ctx_id = 9;
#ifdef REIMS_XRGB_COMPUTE
  CHECK(test_ctx.sub && !test_ctx.sub->reims_program);
#else
  CHECK(test_ctx.sub && p2_now() && p2_capacity >= 2048);
#endif
}
/* An ordinary RGBA copy has no XRGB alpha fixup. Use renderer-owned FBO
 * bindings for this path, as expected by vrend_renderer_blit_fbo. */
static void ordinary_copy(void) {
  const unsigned char color[] = {17, 91, 215, 83}, zero[4] = {0};
  unsigned char result[4] = {0};
  struct vrend_resource src = {
      .base = {.target = PIPE_TEXTURE_2D, .format = VIRGL_FORMAT_R8G8B8A8_UNORM,
               .width0 = 1, .height0 = 1, .depth0 = 1, .array_size = 1},
      .gl_id = texture(1, 1, GL_RGBA8, color, GL_RGBA), .target = GL_TEXTURE_2D,
      .storage_bits = VREND_STORAGE_GL_TEXTURE | VREND_STORAGE_GL_IMMUTABLE};
  struct vrend_resource dst = src;
  dst.gl_id = texture(1, 1, GL_RGBA8, zero, GL_RGBA);
  struct pipe_blit_info b = {
      .src = {.box = {0, 0, 0, 1, 1, 1}, .format = src.base.format},
      .dst = {.box = {0, 0, 0, 1, 1, 1}, .format = dst.base.format},
      .mask = PIPE_MASK_RGBA, .filter = PIPE_TEX_FILTER_NEAREST};
  CHECK(_putenv_s("REIMS_XRGB_BLIT", "") == 0);
  glBindFramebuffer(GL_FRAMEBUFFER, test_ctx.sub->fb_id);
  glDisable(GL_SCISSOR_TEST);
  glDisable(GL_FRAMEBUFFER_SRGB);
  glDisable(GL_RASTERIZER_DISCARD);
  struct saved state = snapshot();
  vrend_renderer_blit_int(&test_ctx, &src, &dst, &b);
  same_state(state);
  glGetTexImage(GL_TEXTURE_2D, 0, GL_RGBA, GL_UNSIGNED_BYTE, result);
  CHECK(!memcmp(color, result, sizeof(result)));
  glDeleteTextures(1, &src.gl_id);
  glDeleteTextures(1, &dst.gl_id);
  CHECK(glGetError() == GL_NO_ERROR);
}
static void dispatch_fini(void) {
  ordinary_copy();
  vrend_blitter_fini();
  vrend_destroy_sub_context(test_ctx.sub);
  CHECK(list_is_empty(&test_ctx.sub_ctxs));
  CHECK(glGetError() == GL_NO_ERROR);
#ifdef REIMS_XRGB_COMPUTE
  CHECK(hits == 261 && fallbacks == 8);
  printf("dispatch compute=%u fallback=%u ordinary=1 program teardown passed\n", hits, fallbacks);
#else
  CHECK(!atomic_load(&p2_dropped));
  printf("dispatch operations=%llu records=%llu private FBO teardown passed\n",
         (unsigned long long)atomic_load(&p2_operations),
         (unsigned long long)atomic_load(&p2_reserved));
#endif
}

static void production_blit(GLuint st, GLuint dt, GLuint base, int w, int h,
                            int dw, int dh, int sx, int sy, int dx, int dy,
                            int rw, int rh, bool flip, GLenum filter, bool view) {
  struct vrend_resource src = {
      .base = {.target = PIPE_TEXTURE_2D, .format = VIRGL_FORMAT_B8G8R8X8_UNORM,
               .width0 = w, .height0 = h, .depth0 = 1, .array_size = 1},
      .gl_id = st, .target = GL_TEXTURE_2D,
      .storage_bits = VREND_STORAGE_GL_TEXTURE | VREND_STORAGE_GL_IMMUTABLE};
  struct vrend_resource dst = src;
  dst.gl_id = base;
  dst.base.width0 = dw;
  dst.base.height0 = dh;
  dst.base.format = view ? VIRGL_FORMAT_R8G8B8A8_SRGB : VIRGL_FORMAT_R8G8B8A8_UNORM;
  struct pipe_blit_info b = {
      .src = {.box = {sx, sy + rh, 0, rw, -rh, 1}, .format = src.base.format},
      .dst = {.box = {dx, dy, 0, rw, rh, 1}, .format = VIRGL_FORMAT_R8G8B8A8_UNORM},
      .mask = PIPE_MASK_RGBA, .render_condition_enable = true,
      .filter = filter == GL_LINEAR ? PIPE_TEX_FILTER_LINEAR : PIPE_TEX_FILTER_NEAREST};
  if (!flip) {
    b.src.box.y = sy;
    b.src.box.height = rh;
    struct vrend_blit_info i = {.b = b, .src_view = st, .dst_view = dt,
                                 .swizzle = {0, 1, 2, 3}};
#ifdef REIMS_XRGB_COMPUTE
    vrend_renderer_prepare_blit_extra_info(&test_ctx, &src, &dst, &i);
    CHECK(reims_xrgb_static(&test_ctx, &src, &dst, &i) == XRGB_BOX);
#else
    CHECK(p2_xrgb_static_reason(&test_ctx, &src, &dst, &i) == 1048);
#endif
    return;
  }
  const char *gate = (mode == UNSET_GATE || mode == UNSET_REJECT) ? "" :
                     (mode == OFF_PASS || mode == OFF_REJECT) ? "0" : "1";
#ifdef REIMS_XRGB_COMPUTE
  CHECK(_putenv_s("REIMS_XRGB_COMPUTE", gate) == 0);
#else
  CHECK(_putenv_s("REIMS_XRGB_BLIT", gate) == 0);
#endif
  if (mode >= UNSET_REJECT && mode <= ON_REJECT) {
    b.scissor_enable = true;
    b.scissor.maxx = dw;
    b.scissor.maxy = dh;
    b.alpha_blend = true; /* scissor must win first */
  }
#ifdef REIMS_XRGB_COMPUTE
  struct saved before = snapshot();
  bool busy = mode == BUSY_IMAGE || mode == BUSY_SECOND;
  unsigned unit = mode == BUSY_SECOND;
  if (busy)
    glBindImageTexture(unit, st, 0, GL_FALSE, 0, GL_READ_ONLY, GL_RGBA8);
  struct saved bound = snapshot();
  unsigned prior = switches;
  texture_queries = image_queries = 0;
  vrend_renderer_blit_int(&test_ctx, &src, &dst, &b);
  unsigned renderer_texture_queries = texture_queries;
  unsigned renderer_image_queries = image_queries;
  CHECK(glGetError() == GL_NO_ERROR);
  same_state(bound);
  CHECK(glIsTexture(base) && glIsTexture(dt) && glIsTexture(st));
  if (busy) {
    CHECK(!renderer_texture_queries && renderer_image_queries == unit + 1);
    printf("busy unit=%u glIsTexture=%u glGetIntegeri_v=%u\n", unit, renderer_texture_queries, renderer_image_queries);
    glBindImageTexture(unit, 0, before.images[unit][1], before.images[unit][2],
                       before.images[unit][3], before.images[unit][4], before.images[unit][5]);
  }
  if (mode == HIT) {
    CHECK(renderer_texture_queries == (view ? 3u : 2u) && renderer_image_queries == 12);
    CHECK(switches == prior);
    CHECK(test_ctx.sub->reims_program && glIsProgram(test_ctx.sub->reims_program));
    if (!program_id)
      program_id = test_ctx.sub->reims_program;
    CHECK(program_id == test_ctx.sub->reims_program);
    ++hits;
  } else {
    CHECK(switches == prior + 2 && test_ctx.sub->reims_program == program_id);
    ++fallbacks;
  }
#else
  /* Make exactly one private FBO incomplete with a multisample attachment.
   * The driver performs both checks. No GL entry points are replaced. */
  GLuint *ids = test_ctx.sub->xrgb_blit_fb_ids;
  GLuint extra = 0;
  if (mode == BAD_READ || mode == BAD_DRAW) {
    CHECK(ids[0] && ids[1]);
    GLint saved, saved_rb;
    glGetIntegerv(GL_READ_FRAMEBUFFER_BINDING, &saved);
    glGetIntegerv(GL_RENDERBUFFER_BINDING, &saved_rb);
    glGenRenderbuffers(1, &extra);
    glBindRenderbuffer(GL_RENDERBUFFER, extra);
    glRenderbufferStorageMultisample(GL_RENDERBUFFER, 4, GL_RGBA8, dw, dh);
    glBindFramebuffer(GL_READ_FRAMEBUFFER, ids[mode == BAD_DRAW]);
    glFramebufferRenderbuffer(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT1, GL_RENDERBUFFER, extra);
    glBindFramebuffer(GL_READ_FRAMEBUFFER, saved);
    glBindRenderbuffer(GL_RENDERBUFFER, saved_rb);
  }
  uint64_t first = atomic_load(&p2_reserved);
  vrend_renderer_blit_int(&test_ctx, &src, &dst, &b);
  CHECK(wglGetCurrentContext() == owner);
  CHECK(glGetError() == GL_NO_ERROR);
  CHECK(first < p2_capacity && first < atomic_load(&p2_reserved));
  struct p2_record *r = &p2_buffer[first];
  CHECK(r->event == 6 && r->arg0 == st && r->arg1 != 0);
  CHECK(view ? r->arg1 != base && !glIsTexture(r->arg1) : r->arg1 == base);
  CHECK(glIsTexture(base) && glIsTexture(dt) && glIsTexture(st));
  if (mode < FIRST_HIT) {
    CHECK(!ids[0] && !ids[1]);
    return;
  }
  for (unsigned j = 0; j < 2; j++) {
    CHECK(glIsFramebuffer(ids[j]));
    if (!private_ids[j])
      private_ids[j] = ids[j];
    CHECK(private_ids[j] == ids[j]);
    GLint saved, attached = -1;
    glGetIntegerv(GL_READ_FRAMEBUFFER_BINDING, &saved);
    glBindFramebuffer(GL_READ_FRAMEBUFFER, ids[j]);
    glGetFramebufferAttachmentParameteriv(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT0,
                                          GL_FRAMEBUFFER_ATTACHMENT_OBJECT_TYPE, &attached);
    if (extra && j == (unsigned)(mode == BAD_DRAW)) {
      glFramebufferRenderbuffer(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT1, GL_RENDERBUFFER, 0);
      glDeleteRenderbuffers(1, &extra);
    }
    glBindFramebuffer(GL_READ_FRAMEBUFFER, saved);
    CHECK(attached == GL_NONE);
  }
#endif
}
