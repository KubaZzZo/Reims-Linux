/* Compile the helper extracted from the shipping patch against a GL state
 * model. This tests admission and state restoration without a VM or GPU.
 * It cannot establish real GL pixel correctness or performance. */
#include <assert.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <stdatomic.h>
#include <limits.h>
typedef unsigned GLuint;
typedef int GLint;
typedef unsigned GLenum;
typedef unsigned char GLboolean;
typedef float GLfloat;
enum {
 GL_MAX_VIEWPORTS, GL_NONE, GL_TEXTURE_2D, GL_RGBA8, GL_TEXTURE_BINDING_2D,
 GL_TEXTURE_INTERNAL_FORMAT, GL_SCISSOR_TEST, GL_FRAMEBUFFER_SRGB,
 GL_RASTERIZER_DISCARD, GL_READ_FRAMEBUFFER_BINDING,
 GL_DRAW_FRAMEBUFFER_BINDING, GL_SCISSOR_BOX, GL_COLOR_WRITEMASK,
 GL_READ_FRAMEBUFFER, GL_DRAW_FRAMEBUFFER, GL_COLOR_ATTACHMENT0,
 GL_FRAMEBUFFER_COMPLETE, GL_COLOR_BUFFER_BIT, GL_COLOR,
 PIPE_TEXTURE_2D, VIRGL_FORMAT_B8G8R8X8_UNORM,
 VIRGL_FORMAT_R8G8B8A8_UNORM, VIRGL_FORMAT_R8G8B8A8_SRGB,
 feat_viewport_array
};
#define GL_FALSE 0
#define GL_TRUE 1
#define PIPE_SWIZZLE_X 0
#define PIPE_SWIZZLE_Y 1
#define PIPE_SWIZZLE_Z 2
#define PIPE_SWIZZLE_1 5
#define PIPE_MASK_RGBA 15
#define PIPE_TEX_FILTER_NEAREST 0
#define PIPE_TEX_FILTER_LINEAR 1
#define VREND_STORAGE_GUEST_MEMORY 1
#define VREND_STORAGE_GL_TEXTURE 2
#define VREND_STORAGE_GL_IMMUTABLE 64
#define VIRGL_TEXTURE_NEED_SWIZZLE 1
struct pipe_box {int x,y,z,width,height,depth;};
struct endpoint {unsigned format,level;struct pipe_box box;};
struct pipe_blit_info {
 struct endpoint src,dst;
 unsigned mask,filter;
 bool scissor_enable,alpha_blend,render_condition_enable;
};
struct vrend_resource {
 struct {unsigned target,format,depth0,array_size,last_level,nr_samples,width0,height0;} base;
 GLuint gl_id,target,storage_bits,memobj,rbo_id;
 bool y_0_top,is_imported;
 void *egl_image,*gbm_bo;
};
struct vrend_blit_info {
 struct pipe_blit_info b;
 GLuint src_view,dst_view,gl_filter;
 unsigned swizzle[4];
 bool needs_manual_srgb_decode,needs_manual_srgb_encode;
 int src_y1,src_y2,dst_y1,dst_y2;
};
struct sub {GLuint xrgb_blit_fb_ids[2],cond_render_q_id,cond_render_gl_mode;};
struct vrend_context {struct sub *sub;};
struct vrend_format_table {unsigned internalformat,swizzle[4],flags;};
static struct {bool use_gles;} vrend_state;
static bool viewport=true,redblue=false;
static struct vrend_format_table sf={GL_RGBA8,{0,1,2,5},1};
static struct vrend_format_table df={GL_RGBA8,{255,255,255,255},0};
static bool has_feature(unsigned f) {(void)f;return viewport;}
static const struct vrend_format_table *vrend_get_format_table_entry(unsigned f)
{return f==VIRGL_FORMAT_B8G8R8X8_UNORM?&sf:&df;}
static GLuint vrend_resource_get_internal_format_override(struct vrend_resource *r)
{(void)r;return GL_NONE;}
static bool vrend_blit_needs_redblue_swizzle(struct vrend_resource *s,
 struct vrend_resource *d,const struct pipe_blit_info *b)
{(void)s;(void)d;(void)b;return redblue;}

enum { TEST_MAX_VIEWPORTS = 65 };
static GLint max_viewports=16;
static bool global_scissor_disabled;
struct state {GLint texture,read,draw,scissor[4],other_boxes[TEST_MAX_VIEWPORTS-1][4];GLboolean mask[4],scissor_on[TEST_MAX_VIEWPORTS],srgb,discard;};
static struct state state;
static bool complete=true;
static int src_actual=GL_RGBA8,dst_actual=GL_RGBA8,blits,clears;
static int src_rect[4],dst_rect[4],clear_rect[4];
static GLuint source_view,destination_view;
static void glGetIntegerv(GLenum p,GLint *v) {
 if(p==GL_MAX_VIEWPORTS)*v=max_viewports;
 else if(p==GL_TEXTURE_BINDING_2D)*v=state.texture;
 else if(p==GL_READ_FRAMEBUFFER_BINDING)*v=state.read;
 else {assert(p==GL_DRAW_FRAMEBUFFER_BINDING);*v=state.draw;}
}
static void glBindTexture(GLenum t,GLuint n) {assert(t==GL_TEXTURE_2D);state.texture=n;}
static void glGetTexLevelParameteriv(GLenum t,int l,GLenum p,GLint *v) {
 assert(t==GL_TEXTURE_2D&&l==0&&p==GL_TEXTURE_INTERNAL_FORMAT);
 assert((GLuint)state.texture==source_view||(GLuint)state.texture==destination_view);
 *v=(GLuint)state.texture==source_view?src_actual:dst_actual;
}
static GLboolean glIsEnabledi(GLenum p,GLuint i) {assert(p==GL_SCISSOR_TEST&&i<(GLuint)max_viewports);return state.scissor_on[i];}
static GLboolean glIsEnabled(GLenum p) {assert(p==GL_FRAMEBUFFER_SRGB||p==GL_RASTERIZER_DISCARD);return p==GL_FRAMEBUFFER_SRGB?state.srgb:state.discard;}
static void glGetIntegeri_v(GLenum p,GLuint i,GLint *v) {assert(p==GL_SCISSOR_BOX&&i==0);memcpy(v,state.scissor,sizeof(state.scissor));}
static void glGetBooleani_v(GLenum p,GLuint i,GLboolean *v) {assert(p==GL_COLOR_WRITEMASK&&i==0);memcpy(v,state.mask,sizeof(state.mask));}
static void glGenFramebuffers(int n,GLuint *v) {assert(n==2);v[0]=91;v[1]=92;}
static void glBindFramebuffer(GLenum p,GLuint n) {if(p==GL_READ_FRAMEBUFFER)state.read=n;else {assert(p==GL_DRAW_FRAMEBUFFER);state.draw=n;}}
static void glFramebufferTexture2D(GLenum p,GLenum a,GLenum t,GLuint n,int l) {
 assert(a==GL_COLOR_ATTACHMENT0&&t==GL_TEXTURE_2D&&l==0);
 if(p==GL_READ_FRAMEBUFFER)assert(state.read==91&&(!n||n==source_view));
 else assert(p==GL_DRAW_FRAMEBUFFER&&state.draw==92&&(!n||n==destination_view));
}
static void glReadBuffer(GLenum p) {assert(p==GL_COLOR_ATTACHMENT0&&state.read==91);}
static void glDrawBuffer(GLenum p) {assert(p==GL_COLOR_ATTACHMENT0&&state.draw==92);}
static GLenum glCheckFramebufferStatus(GLenum p) {(void)p;return complete?GL_FRAMEBUFFER_COMPLETE:0;}
static void glDisablei(GLenum p,GLuint i) {assert(p==GL_SCISSOR_TEST&&i<(GLuint)max_viewports);state.scissor_on[i]=false;}
static void glEnablei(GLenum p,GLuint i) {assert(p==GL_SCISSOR_TEST&&i<(GLuint)max_viewports);state.scissor_on[i]=true;}
static void glDisable(GLenum p) {if(p==GL_SCISSOR_TEST){memset(state.scissor_on,0,(size_t)max_viewports);global_scissor_disabled=true;}else if(p==GL_FRAMEBUFFER_SRGB)state.srgb=false;else {assert(p==GL_RASTERIZER_DISCARD);state.discard=false;}}
static void glEnable(GLenum p) {if(p==GL_FRAMEBUFFER_SRGB)state.srgb=true;else {assert(p==GL_RASTERIZER_DISCARD);state.discard=true;}}
static void glColorMaski(GLuint i,GLboolean r,GLboolean g,GLboolean b,GLboolean a) {assert(i==0);state.mask[0]=r;state.mask[1]=g;state.mask[2]=b;state.mask[3]=a;}
static void glScissorIndexed(GLuint i,GLint x,GLint y,GLint w,GLint h) {assert(i==0);state.scissor[0]=x;state.scissor[1]=y;state.scissor[2]=w;state.scissor[3]=h;}
static void glScissorIndexedv(GLuint i,const GLint *v) {assert(i==0);memcpy(state.scissor,v,sizeof(state.scissor));}
static void glBlitFramebuffer(int x0,int y0,int x1,int y1,int dx0,int dy0,int dx1,int dy1,GLenum m,GLenum f) {
 assert(state.read==91&&state.draw==92&&!state.srgb&&!state.discard);
 /* Model the Intel regression: an indexed disable cannot replace the global call. */
 assert(global_scissor_disabled);
 for(GLint i=0;i<max_viewports;i++)assert(!state.scissor_on[i]);
 assert(m==GL_COLOR_BUFFER_BIT);(void)f;
 int s[]={x0,y0,x1,y1},d[]={dx0,dy0,dx1,dy1};
 memcpy(src_rect,s,sizeof(s));memcpy(dst_rect,d,sizeof(d));blits++;
}
static void glClearBufferfv(GLenum p,int b,const GLfloat *v) {
 assert(p==GL_COLOR&&b==0&&v[3]==1.0f&&state.draw==92&&state.scissor_on[0]);
 for(GLint i=1;i<max_viewports;i++)assert(!state.scissor_on[i]);
 assert(!state.mask[0]&&!state.mask[1]&&!state.mask[2]&&state.mask[3]);
 assert(!state.srgb&&!state.discard);memcpy(clear_rect,state.scissor,sizeof(clear_rect));clears++;
}

/* PATCH_HELPER */

int main(void) {
 struct sub sub={0};struct vrend_context ctx={&sub};
 struct vrend_resource src={.base={PIPE_TEXTURE_2D,VIRGL_FORMAT_B8G8R8X8_UNORM,1,1,0,0,1920,1080},.gl_id=7,.target=GL_TEXTURE_2D,.storage_bits=0x43};
 struct vrend_resource dst=src;dst.gl_id=22;dst.base.format=VIRGL_FORMAT_R8G8B8A8_UNORM;
 struct vrend_blit_info info={.b={.src={VIRGL_FORMAT_B8G8R8X8_UNORM,0,{0,1080,0,1920,-44,1}},.dst={VIRGL_FORMAT_R8G8B8A8_UNORM,0,{0,0,0,1920,44,1}},.mask=15},.src_view=7,.dst_view=22,.swizzle={0,1,2,3},.src_y1=1036,.src_y2=1080,.dst_y1=44,.dst_y2=0};
 assert(!vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));
 setenv("REIMS_XRGB_BLIT","0",1);assert(!vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));
 setenv("REIMS_XRGB_BLIT","true",1);assert(!vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));
 setenv("REIMS_XRGB_BLIT","1",1);assert(vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));
 unsigned rejected=0;
#define REJECT(field,value) do {__typeof__(field) saved=(field);(field)=(value);assert(!vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));(field)=saved;rejected++;}while(0)
 REJECT(vrend_state.use_gles,true);REJECT(viewport,false);
 REJECT(src.target,99);REJECT(dst.base.target,99);
 REJECT(src.base.depth0,2);REJECT(dst.base.array_size,2);
 REJECT(src.base.last_level,1);REJECT(dst.base.nr_samples,4);
 REJECT(src.y_0_top,true);REJECT(dst.is_imported,true);
 REJECT(src.egl_image,(void*)1);REJECT(dst.gbm_bo,(void*)1);
 REJECT(src.memobj,1);REJECT(dst.rbo_id,1);
 REJECT(src.storage_bits,0x43|8);REJECT(dst.storage_bits,0x43|128);
 REJECT(src.storage_bits,1);REJECT(src.gl_id,0);REJECT(dst.gl_id,7);
 REJECT(src.base.format,VIRGL_FORMAT_R8G8B8A8_UNORM);
 REJECT(info.b.src.format,99);REJECT(info.b.dst.format,VIRGL_FORMAT_R8G8B8A8_SRGB);
 REJECT(dst.base.format,99);REJECT(sf.internalformat,99);REJECT(df.internalformat,99);
 REJECT(sf.swizzle[0],2);REJECT(sf.swizzle[3],3);REJECT(df.flags,1);
 REJECT(info.src_view,99);REJECT(info.dst_view,0);
 REJECT(info.needs_manual_srgb_decode,true);REJECT(info.needs_manual_srgb_encode,true);
 REJECT(redblue,true);REJECT(info.swizzle[2],0);
 REJECT(info.b.src.level,1);REJECT(info.b.dst.level,1);
 REJECT(info.b.mask,7);REJECT(info.b.scissor_enable,true);REJECT(info.b.alpha_blend,true);
 REJECT(sub.cond_render_q_id,1);REJECT(sub.cond_render_gl_mode,1);
 REJECT(info.b.filter,2);REJECT(info.b.src.box.z,1);REJECT(info.b.dst.box.z,1);
 REJECT(info.b.src.box.depth,2);REJECT(info.b.dst.box.depth,2);
 REJECT(info.b.src.box.x,-1);REJECT(info.b.dst.box.x,-1);REJECT(info.b.dst.box.y,-1);
 REJECT(info.b.src.box.width,0);REJECT(info.b.dst.box.width,1919);
 REJECT(info.b.dst.box.height,0);REJECT(info.b.src.box.height,44);
 REJECT(info.b.src.box.height,INT_MIN);REJECT(info.b.src.box.y,43);
 REJECT(info.b.src.box.y,1081);REJECT(info.b.dst.box.y,1080);
 REJECT(info.b.src.box.x,INT_MAX);REJECT(info.b.dst.box.x,INT_MAX);
 dst.base.format=VIRGL_FORMAT_R8G8B8A8_SRGB;
 REJECT(info.dst_view,22);info.dst_view=56;
 assert(vrend_xrgb_blit_eligible(&ctx,&src,&dst,&info));
 const GLint viewport_counts[]={1,4,16,37,65};
 for(unsigned count=0;count<sizeof(viewport_counts)/sizeof(viewport_counts[0]);count++)
 for(int pattern=0;pattern<4;pattern++)
 for(int h=44;h<=194;h+=150)for(int bits=0;bits<128;bits++) {
  max_viewports=viewport_counts[count];
  global_scissor_disabled=false;
  info.b.src.box.height=-h;info.b.dst.box.height=h;
  info.src_y1=1080-h;info.dst_y1=h;
  if(h==44){dst.base.format=VIRGL_FORMAT_R8G8B8A8_UNORM;info.dst_view=22;dst.base.height0=44;}
  else {dst.base.format=VIRGL_FORMAT_R8G8B8A8_SRGB;info.dst_view=56;dst.base.height0=1080;info.b.filter=1;info.b.render_condition_enable=true;}
  source_view=info.src_view;destination_view=info.dst_view;
  state=(struct state){.texture=33,.read=34,.draw=35,.scissor={11,12,13,14},.mask={bits&1,(bits>>1)&1,(bits>>2)&1,(bits>>3)&1},.scissor_on={0},.srgb=(bits>>5)&1,.discard=(bits>>6)&1};
  for(GLint i=0;i<max_viewports;i++)state.scissor_on[i]=
   pattern==0?false:pattern==1?true:pattern==2?(i==0):((i+bits)%3==0);
  state.scissor_on[0]=(bits>>4)&1;
  for(int i=0;i<TEST_MAX_VIEWPORTS-1;i++)for(int j=0;j<4;j++)state.other_boxes[i][j]=100+i*4+j;
  struct state saved=state;
  assert(vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));assert(!memcmp(&saved,&state,sizeof(state)));
  assert(src_rect[0]==0&&src_rect[1]==1080-h&&src_rect[2]==1920&&src_rect[3]==1080);
  assert(dst_rect[0]==0&&dst_rect[1]==h&&dst_rect[2]==1920&&dst_rect[3]==0);
  assert(clear_rect[0]==0&&clear_rect[1]==0&&clear_rect[2]==1920&&clear_rect[3]==h);
 }
 /* Non-origin destination must clear alpha only in the destination rect. */
 info.b.src.box.x=10;info.b.src.box.width=32;
 info.b.src.box.y=100;info.b.src.box.height=-8;
 info.b.dst.box.x=20;info.b.dst.box.y=30;
 info.b.dst.box.width=32;info.b.dst.box.height=8;
 info.src_y1=92;info.src_y2=100;info.dst_y1=38;info.dst_y2=30;
 struct state offset_saved=state;
 assert(vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));
 assert(!memcmp(&offset_saved,&state,sizeof(state)));
 assert(clear_rect[0]==20&&clear_rect[1]==30&&clear_rect[2]==32&&clear_rect[3]==8);
 assert(src_rect[0]==10&&src_rect[1]==92&&src_rect[2]==42&&src_rect[3]==100);
 assert(dst_rect[0]==20&&dst_rect[1]==38&&dst_rect[2]==52&&dst_rect[3]==30);
 struct state saved=state;int before=blits;
 complete=false;assert(!vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));assert(!memcmp(&saved,&state,sizeof(state))&&blits==before);
 complete=true;dst_actual=99;assert(!vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));assert(!memcmp(&saved,&state,sizeof(state))&&blits==before);
 dst_actual=GL_RGBA8;src_actual=99;assert(!vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));assert(!memcmp(&saved,&state,sizeof(state))&&blits==before);
 assert(blits==5121&&clears==5121);
 src_actual=GL_RGBA8;
 max_viewports=0;assert(!vrend_renderer_try_xrgb_blit(&ctx,&src,&dst,&info));
 assert(!memcmp(&saved,&state,sizeof(state))&&blits==before);
 printf("PASS %u rejection cases, 5120 admitted state combinations across 1/4/16/37/65 viewports, offset rect, actual-format and incomplete-FBO fallback\n",rejected);
}
