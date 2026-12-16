/* SPDX-License-Identifier: MIT
 * Run verbatim production functions extracted by run-xrgb-real-gl.py.
 */
#include <epoxy/gl.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <windows.h>
#define CHECK(e)                                                               \
  do {                                                                         \
    if (!(e)) {                                                                \
      fprintf(stderr, "FAIL line %d: %s GL=0x%x Win32=%lu\n", __LINE__, #e,    \
              glGetError(), (unsigned long)GetLastError());                    \
      exit(1);                                                                 \
    }                                                                          \
  } while (0)
#ifdef A2_DISPATCH
#ifdef REIMS_XRGB_COMPUTE
/* Forward renderer queries to the real driver. Exclude fixture snapshots. */
static unsigned texture_queries, image_queries;
#undef glIsTexture
#undef glGetIntegeri_v
#define glIsTexture(...) (++texture_queries, epoxy_glIsTexture(__VA_ARGS__))
#define glGetIntegeri_v(...) (++image_queries, epoxy_glGetIntegeri_v(__VA_ARGS__))
#endif
#include "vrend/vrend_renderer.c"
#ifdef REIMS_XRGB_COMPUTE
#undef glIsTexture
#undef glGetIntegeri_v
#define glIsTexture epoxy_glIsTexture
#define glGetIntegeri_v epoxy_glGetIntegeri_v
#endif
#else
#include "production.inc"
#endif
static uint32_t rng = 0x4b57494e;
static unsigned char random_byte(void) {
  rng ^= rng << 13;
  rng ^= rng >> 17;
  rng ^= rng << 5;
  return (unsigned char)rng;
}
struct saved {
  GLint read, draw, scissor[4], viewport[4], texture;
  GLboolean mask[4], clip, srgb, dither, discard, indexed_clip[16];
#ifdef REIMS_XRGB_COMPUTE
  GLint program, pipeline, images[2][6];
#endif
  HGLRC ctx;
};
static struct saved snapshot(void) {
  struct saved s = {0};
  glGetIntegerv(GL_READ_FRAMEBUFFER_BINDING, &s.read);
  glGetIntegerv(GL_DRAW_FRAMEBUFFER_BINDING, &s.draw);
  glGetIntegerv(GL_SCISSOR_BOX, s.scissor);
  glGetIntegerv(GL_VIEWPORT, s.viewport);
  glGetBooleani_v(GL_COLOR_WRITEMASK, 0, s.mask);
  s.clip = glIsEnabled(GL_SCISSOR_TEST);
  glGetIntegerv(GL_TEXTURE_BINDING_2D, &s.texture);
  s.discard = glIsEnabled(GL_RASTERIZER_DISCARD);
  for (unsigned j = 0; j < 16; j++)
    s.indexed_clip[j] = glIsEnabledi(GL_SCISSOR_TEST, j);
  s.srgb = glIsEnabled(GL_FRAMEBUFFER_SRGB);
  s.dither = glIsEnabled(GL_DITHER);
#ifdef REIMS_XRGB_COMPUTE
  const GLenum props[] = {GL_IMAGE_BINDING_NAME, GL_IMAGE_BINDING_LEVEL,
                          GL_IMAGE_BINDING_LAYERED, GL_IMAGE_BINDING_LAYER,
                          GL_IMAGE_BINDING_ACCESS, GL_IMAGE_BINDING_FORMAT};
  for (unsigned i = 0; i < 2; ++i)
    for (unsigned j = 0; j < 6; ++j)
      glGetIntegeri_v(props[j], i, &s.images[i][j]);
  glGetIntegerv(GL_CURRENT_PROGRAM, &s.program);
  glGetIntegerv(GL_PROGRAM_PIPELINE_BINDING, &s.pipeline);
#endif
  s.ctx = wglGetCurrentContext();
  return s;
}
static void same_state(struct saved a) {
  struct saved b = snapshot();
#ifdef REIMS_XRGB_COMPUTE
  CHECK(a.program == b.program && a.pipeline == b.pipeline);
  CHECK(!memcmp(a.images, b.images, sizeof(a.images)));
#endif
  CHECK(a.read == b.read && a.draw == b.draw);
  CHECK(!memcmp(a.scissor, b.scissor, sizeof(a.scissor)));
  CHECK(!memcmp(a.viewport, b.viewport, sizeof(a.viewport)));
  CHECK(!memcmp(a.mask, b.mask, sizeof(a.mask)));
  CHECK(a.texture == b.texture && a.discard == b.discard);
  CHECK(!memcmp(a.indexed_clip, b.indexed_clip, sizeof(a.indexed_clip)));
  CHECK(a.clip == b.clip && a.srgb == b.srgb && a.dither == b.dither &&
        a.ctx == b.ctx);
}
static GLuint texture(int w, int h, GLenum internal, const void *data,
                      GLenum format) {
  GLuint t;
  glGenTextures(1, &t);
  glBindTexture(GL_TEXTURE_2D, t);
  glTexStorage2D(GL_TEXTURE_2D, 1, internal, w, h);
  glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, w, h, format, GL_UNSIGNED_BYTE, data);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  CHECK(glGetError() == GL_NO_ERROR);
  return t;
}
static GLuint framebuffer(GLuint t) {
  GLuint f;
  glGenFramebuffers(1, &f);
  glBindFramebuffer(GL_FRAMEBUFFER, f);
  glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, t,
                         0);
  CHECK(glCheckFramebufferStatus(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE);
  return f;
}
#ifdef A2_DISPATCH
#include "xrgb-a2-dispatch.h"
#else
#include "xrgb-test-adapter.h"
#endif
static unsigned cases, failures;
static bool index0_only;
static void run_case(int w, int h, int dw, int dh, int sx, int sy, int dx,
                     int dy, int rw, int rh, bool flip, bool view,
                     GLenum filter, unsigned mask, bool clip, bool srgb) {
  size_t ns = (size_t)w * h * 4, nd = (size_t)dw * dh * 4;
  unsigned char *src = malloc(ns), *initial = malloc(nd), *got = malloc(nd),
                *want = malloc(nd);
  CHECK(src && initial && got && want);
  for (size_t i = 0; i < ns; i++)
    src[i] = random_byte();
  for (size_t i = 3; i < ns; i += 4)
    src[i] %= 255;
  for (size_t i = 0; i < nd; i++)
    initial[i] = random_byte();
  memcpy(want, initial, nd);
  for (int y = 0; flip && y < rh; y++)
    for (int x = 0; x < rw; x++) {
      size_t s = ((size_t)(sy + (flip ? rh - 1 - y : y)) * w + sx + x) * 4,
             d = ((size_t)(dy + y) * dw + dx + x) * 4;
      want[d] = src[s + 2];
      want[d + 1] = src[s + 1];
      want[d + 2] = src[s];
      want[d + 3] = 255;
    }
  GLenum storage = GL_RGBA8;
#ifdef A2_DISPATCH
  if (mode == BAD_FORMAT)
    storage = GL_RGBA16; /* valid normalized texture, mismatched metadata */
#endif
  GLuint st = texture(w, h, storage, src, GL_BGRA);
  const GLint rgb1[] = {GL_RED, GL_GREEN, GL_BLUE, GL_ONE};
  glTexParameteriv(GL_TEXTURE_2D, GL_TEXTURE_SWIZZLE_RGBA, rgb1);
  GLuint base = texture(dw, dh, view ? GL_SRGB8_ALPHA8 : GL_RGBA8, initial,
                        GL_RGBA),
         dt = base;
  if (view) {
    glGenTextures(1, &dt);
    glTextureView(dt, GL_TEXTURE_2D, base, GL_RGBA8, 0, 1, 0, 1);
    glBindTexture(GL_TEXTURE_2D, dt);
    GLint internal;
    glGetTexLevelParameteriv(GL_TEXTURE_2D, 0, GL_TEXTURE_INTERNAL_FORMAT,
                             &internal);
    CHECK(internal == GL_RGBA8);
  }
  GLuint sf = framebuffer(st), df = framebuffer(dt);
  glBindFramebuffer(GL_READ_FRAMEBUFFER, df);
  glBindFramebuffer(GL_DRAW_FRAMEBUFFER, sf);
  glViewport(3, 5, 17, 19);
  glScissor(1, 2, 3, 4);
  glDisable(GL_SCISSOR_TEST);
  if (clip) {
    if (index0_only)
      glEnablei(GL_SCISSOR_TEST, 0);
    else
      glEnable(GL_SCISSOR_TEST);
  }
  if (srgb)
    glEnable(GL_FRAMEBUFFER_SRGB);
  else
    glDisable(GL_FRAMEBUFFER_SRGB);
  glColorMaski(0, mask & 1, mask & 2, mask & 4, mask & 8);
  if (mask & 1)
    glEnable(GL_RASTERIZER_DISCARD);
  else
    glDisable(GL_RASTERIZER_DISCARD);
  struct saved state = snapshot();
  production_blit(st, dt, base, w, h, dw, dh, sx, sy, dx, dy, rw, rh, flip,
                  filter, view);
  CHECK(glGetError() == GL_NO_ERROR);
  same_state(state);
  glBindFramebuffer(GL_READ_FRAMEBUFFER, df);
  glReadPixels(0, 0, dw, dh, GL_RGBA, GL_UNSIGNED_BYTE, got);
  CHECK(glGetError() == GL_NO_ERROR);
  if (memcmp(got, want, nd)) {
    for (size_t i = 0; i < nd; i++) {
      if (got[i] != want[i]) {
        fprintf(stderr,
                "pixel mismatch case=%u xy=%zu,%zu channel=%zu got=%u want=%u "
                "flip=%d view=%d filter=%x mask=%x clip=%d srgb=%d\n",
                cases, (i / 4) % dw, (i / 4) / dw, i % 4, got[i], want[i], flip,
                view, filter, mask, clip, srgb);
        break;
      }
    }
    failures++;
  }
  glBindFramebuffer(GL_FRAMEBUFFER, 0);
  glDeleteFramebuffers(1, &sf);
  glDeleteFramebuffers(1, &df);
  glDeleteTextures(1, &st);
  if (view)
    glDeleteTextures(1, &dt);
  glDeleteTextures(1, &base);
  free(src);
  free(initial);
  free(got);
  free(want);
  cases++;
}
int main(int argc, char **argv) {
  index0_only = argc == 2 && !strcmp(argv[1], "--index0-only");
  WNDCLASSA wc = {0};
  wc.style = CS_OWNDC;
  wc.lpfnWndProc = DefWindowProcA;
  wc.hInstance = GetModuleHandle(NULL);
  wc.lpszClassName = "ReimsXrgbGLTest";
  CHECK(RegisterClassA(&wc));
  HWND win = CreateWindowA(wc.lpszClassName, "Reims XRGB GL", 0, 0, 0, 16, 16,
                           NULL, NULL, wc.hInstance, NULL);
  CHECK(win);
  HDC dc = GetDC(win);
  PIXELFORMATDESCRIPTOR pf = {0};
  pf.nSize = sizeof(pf);
  pf.nVersion = 1;
  pf.dwFlags = PFD_DRAW_TO_WINDOW | PFD_SUPPORT_OPENGL | PFD_DOUBLEBUFFER;
  pf.iPixelType = PFD_TYPE_RGBA;
  pf.cColorBits = 32;
  int fmt = ChoosePixelFormat(dc, &pf);
  CHECK(fmt);
  CHECK(SetPixelFormat(dc, fmt, &pf));
  HGLRC ctx = wglCreateContext(dc);
  CHECK(ctx && wglMakeCurrent(dc, ctx));
  printf("GL=%s vendor=%s renderer=%s\n", glGetString(GL_VERSION),
         glGetString(GL_VENDOR), glGetString(GL_RENDERER));
#ifdef REIMS_XRGB_COMPUTE
  CHECK(epoxy_gl_version() >= 45);
  GLuint ambient = reims_compute_program(), pipeline;
  CHECK(ambient);
  glGenProgramPipelines(1, &pipeline);
  glBindProgramPipeline(pipeline);
  glUseProgram(ambient);
#else
  CHECK(epoxy_gl_version() >= 43);
#endif
  CHECK(!strstr((const char *)glGetString(GL_RENDERER), "llvmpipe"));
#ifdef A2_DISPATCH
  dispatch_init(dc, ctx);
#endif
  glDisable(GL_DITHER);
  glPixelStorei(GL_PACK_ALIGNMENT, 1);
  glPixelStorei(GL_UNPACK_ALIGNMENT, 1);
#ifdef A2_DISPATCH
  for (mode = UNSET_GATE; mode <= HIT; mode++) {
    run_case(73, 61, 79, 67, 7, 11, 9, 13, 43, 29, true, true,
             GL_NEAREST, 5, true, true);
  }
#ifdef REIMS_XRGB_COMPUTE
  mode = BUSY_SECOND;
  run_case(73, 61, 79, 67, 7, 11, 9, 13, 43, 29, true, true,
           GL_LINEAR, 5, true, true);
#endif
  mode = HIT;
#endif
  for (unsigned view = 0; view < 2; view++)
    for (unsigned flip = 0; flip < 2; flip++)
      for (unsigned filter = 0; filter < 2; filter++)
        for (unsigned mask = 0; mask < 16; mask++)
          for (unsigned clip = 0; clip < 2; clip++)
            for (unsigned srgb = 0; srgb < 2; srgb++)
              run_case(73, 61, 79, 67, 7, 11, 9, 13, 43, 29, flip, view,
                       filter ? GL_LINEAR : GL_NEAREST, mask, clip, srgb);
  /* REIMS_BLIT_DETAIL seq=3 and seq=4, including exact host Y endpoints. */
  run_case(1920, 1080, 1920, 1080, 0, 886, 0, 0, 1920, 194, true, true,
           GL_LINEAR, 5, true, true);
  run_case(1920, 1080, 1920, 44, 0, 1036, 0, 0, 1920, 44, true, false,
           GL_NEAREST, 0, true, false);
#ifdef REIMS_XRGB_COMPUTE
  run_case(1, 1, 1, 1, 0, 0, 0, 0, 1, 1, true, true, GL_NEAREST, 15, true, false);
  glUseProgram(0);
  run_case(31, 17, 37, 23, 5, 3, 11, 9, 26, 14, true, false, GL_LINEAR, 7, false, true);
#ifndef A2_DISPATCH
  finish_compute();
#endif
  glDeleteProgram(ambient);
  glBindProgramPipeline(0);
  glDeleteProgramPipelines(1, &pipeline);
#endif
  CHECK(glGetError() == GL_NO_ERROR);
  printf("RESULT cases=%u failures=%u scissor=%s byte-exact CPU reference, all "
         "pixels and ambient state\n",
         cases, failures, index0_only ? "index0" : "all-index");
#ifdef A2_DISPATCH
  dispatch_fini();
#endif
  CHECK(wglMakeCurrent(NULL, NULL));
  CHECK(wglDeleteContext(ctx));
  ReleaseDC(win, dc);
  DestroyWindow(win);
  UnregisterClassA(wc.lpszClassName, wc.hInstance);
  return failures ? 1 : 0;
}
