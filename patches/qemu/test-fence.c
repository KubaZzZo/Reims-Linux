/* Compile with test-fence.py against the pinned QEMU sources. */
#include <errno.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include "include/qemu/queue.h"

#define CHECK(x) do { if (!(x)) { fprintf(stderr, "line %d: %s\n", __LINE__, #x); exit(1); } } while (0)
#define VIRTIO_GPU_FLAG_FENCE 1
#define VIRTIO_GPU_FLAG_INFO_RING_IDX 2
#define VIRGL_RENDERER_FENCE_FLAG_MERGEABLE 1
#define VIRTIO_GPU_RESP_OK_NODATA 0x1100
#define VIRTIO_GPU_FILL_CMD(h) ((void)0)
#define VIRTIO_DEVICE(g) (g)
#define VIRTIO_GPU_GET_CLASS(g) (&gpu_class)
#define virgl_renderer_force_ctx_0() ((void)0)
#define qemu_log_mask(...) ((void)0)
#define virtio_gpu_stats_enabled(conf) true
#define trace_virtio_gpu_fence_ctrl(...) ((void)0)
#define trace_virtio_gpu_fence_resp(...) ((void)0)
#define trace_virtio_gpu_cmd_suspended(...) ((void)0)
#define trace_virtio_gpu_inc_inflight_fences(...) ((void)0)
#define trace_virtio_gpu_dec_inflight_fences(...) ((void)0)

typedef struct virtio_gpu_ctrl_command {
    struct { uint32_t flags, type, ctx_id, ring_idx; uint64_t fence_id; } cmd_hdr;
    unsigned error, elem, replies, freed;
    bool finished;
    void *vq;
    QTAILQ_ENTRY(virtio_gpu_ctrl_command) next;
} Cmd;
typedef struct {
    bool processing_cmdq, broken;
    struct { bool renderer_blocked; } parent_obj;
    struct { unsigned requests, max_inflight; } stats;
    unsigned inflight;
    QTAILQ_HEAD(, virtio_gpu_ctrl_command) cmdq, fenceq;
} VirtIOGPU;
typedef struct { void (*process_cmd)(VirtIOGPU *, Cmd *); } VirtIOGPUClass;
static VirtIOGPUClass gpu_class;
static int rc, submissions, legacy, context, errors;

static int virgl_renderer_create_fence(int id, uint32_t ctx)
{
    CHECK(ctx == 0 && id > 0);
    legacy++;
    return rc;
}
#if VIRGL_VERSION_MAJOR >= 1
static int virgl_renderer_context_create_fence(uint32_t ctx, uint32_t flags,
                                                uint32_t ring, uint64_t id)
{
    CHECK(ctx == 7 && flags == 1 && ring == 3 && id > UINT32_MAX);
    context++;
    return rc;
}
#endif
static void virtio_error(VirtIOGPU *g, const char *fmt, ...)
{
    errors++;
    g->broken = true;
}
static void virtqueue_detach_element(void *vq, unsigned *elem, unsigned len)
{
    CHECK(vq == elem && !len && !*elem);
    (*elem)++;
}
static void virtio_gpu_ctrl_response_nodata(VirtIOGPU *g, Cmd *cmd, unsigned type)
{
    CHECK(type == VIRTIO_GPU_RESP_OK_NODATA && !cmd->freed && !cmd->elem);
    cmd->replies++;
    cmd->finished = true;
}
static void g_free(Cmd *cmd) { CHECK(!cmd->freed); cmd->freed++; }
#include "qemu.inc"

static void run(bool ring, int failure)
{
    VirtIOGPU g = {0};
    Cmd prior = {0}, target = {0}, tail = {0};
    uint64_t id = ring ? (1ULL << 32) + 10 : 10;
    QTAILQ_INIT(&g.cmdq);
    QTAILQ_INIT(&g.fenceq);
    prior.cmd_hdr.flags = VIRTIO_GPU_FLAG_FENCE | (ring ? VIRTIO_GPU_FLAG_INFO_RING_IDX : 0);
    prior.cmd_hdr.ctx_id = 7;
    prior.cmd_hdr.ring_idx = 3;
    prior.cmd_hdr.fence_id = id - 1;
    target.cmd_hdr = prior.cmd_hdr;
    target.cmd_hdr.fence_id = id;
    target.vq = &target.elem;
    tail.vq = &tail.elem;
    rc = submissions = errors = legacy = context = 0;
    QTAILQ_INSERT_TAIL(&g.cmdq, &prior, next);
    virtio_gpu_process_cmdq(&g);
    CHECK(g.inflight == 1 && !prior.freed && !prior.replies);
    rc = failure;
    QTAILQ_INSERT_TAIL(&g.cmdq, &target, next);
    QTAILQ_INSERT_TAIL(&g.cmdq, &tail, next);
    virtio_gpu_process_cmdq(&g);
    CHECK(QTAILQ_EMPTY(&g.cmdq) && !g.processing_cmdq && g.stats.requests == 3);
    CHECK((ring ? context : legacy) == 2 && (ring ? legacy : context) == 0);
    CHECK(QTAILQ_FIRST(&g.fenceq) == &prior && !prior.freed && !prior.replies);
    unsigned before = g.inflight;
    CHECK(!target.replies && !prior.replies);
    /* A higher callback must never report success for a failed fence. */
#if VIRGL_VERSION_MAJOR >= 1
    if (ring) {
        virgl_write_context_fence(&g, 7, 3, id + 1);
    } else
#endif
    {
        virgl_write_fence(&g, id + 1);
    }
    CHECK(QTAILQ_EMPTY(&g.fenceq) && !g.inflight && prior.freed && prior.replies == 1);
    CHECK(target.finished && target.freed && tail.finished && tail.freed);
    if (failure) {
        printf("ring=%d rc=%d inflight_before_callback=%u failed_cmd_replies=%u\n",
               ring, failure, before, target.replies);
        CHECK(before == 1 && g.stats.max_inflight == 1 && g.broken && errors == 1);
        CHECK(submissions == 2 && target.elem && tail.elem && !target.replies && !tail.replies);
    } else {
        CHECK(before == 2 && g.stats.max_inflight == 2 && !g.broken && !errors);
        CHECK(submissions == 3 && !target.elem && !tail.elem && target.replies == 1 && tail.replies == 1);
    }
}

int main(void)
{
    gpu_class.process_cmd = virtio_gpu_virgl_process_cmd;
    run(false, 0);
#if VIRGL_VERSION_MAJOR >= 1
    run(true, 0);
    run(true, -EINVAL);
    run(true, ENOMEM);
    run(true, -1);
#endif
    run(false, ENOMEM);
    run(false, EINVAL);
    return 0;
}
