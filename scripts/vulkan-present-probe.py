#!/usr/bin/env python3
"""X11 Vulkan transfer-clear/present probe; requires vulkan-probe.py beside it.

No renderer fallback. Each Vulkan entry/return is flushed to JSONL. Run under
an external deadline; an ICD or WSI worker can exceed Vulkan API timeouts.
"""
import argparse
import ctypes as c
import importlib.util
import pathlib
import time
import sys

sys.dont_write_bytecode = True

spec = importlib.util.spec_from_file_location("offscreen", pathlib.Path(__file__).with_name("vulkan-probe.py"))
v = importlib.util.module_from_spec(spec)
spec.loader.exec_module(v)
U32, U64, PTR, struct = v.U32, v.U64, v.PTR, v.struct

Screen = struct("Screen", [("root", U32), ("colormap", U32), ("white", U32), ("black", U32),
                          ("input", U32), ("width", c.c_uint16), ("height", c.c_uint16),
                          ("mmWidth", c.c_uint16), ("mmHeight", c.c_uint16),
                          ("minMaps", c.c_uint16), ("maxMaps", c.c_uint16),
                          ("visual", U32), ("backing", c.c_uint8), ("save", c.c_uint8),
                          ("depth", c.c_uint8), ("allowed", c.c_uint8)])
Iterator = struct("Iterator", [("data", c.POINTER(Screen)), ("rem", c.c_int), ("index", c.c_int)])
XcbSurface = struct("XcbSurface", [("s", U32), ("next", PTR), ("flags", U32), ("connection", PTR), ("window", U32)])
Extent = U32 * 2
Caps = struct("Caps", [("min", U32), ("max", U32), ("current", Extent), ("minExtent", Extent),
                      ("maxExtent", Extent), ("layers", U32), ("transforms", U32),
                      ("currentTransform", U32), ("composite", U32), ("usage", U32)])
Format = struct("Format", [("format", U32), ("space", U32)])
Swapchain = struct("Swapchain", [("s", U32), ("next", PTR), ("flags", U32), ("surface", U64),
                                ("count", U32), ("format", U32), ("space", U32), ("extent", Extent),
                                ("layers", U32), ("usage", U32), ("sharing", U32), ("familyCount", U32),
                                ("families", PTR), ("transform", U32), ("composite", U32), ("mode", U32),
                                ("clipped", U32), ("old", U64)])
Present = struct("Present", [("s", U32), ("next", PTR), ("waitCount", U32), ("waits", PTR),
                            ("count", U32), ("swaps", c.POINTER(U64)), ("indices", c.POINTER(U32)), ("results", PTR)])


def xwindow(width, height):
    x = c.CDLL("libxcb.so.1")
    signatures = {
        "xcb_connect": ([c.c_char_p, PTR], PTR),
        "xcb_connection_has_error": ([PTR], c.c_int),
        "xcb_get_setup": ([PTR], PTR),
        "xcb_setup_roots_iterator": ([PTR], Iterator),
        "xcb_generate_id": ([PTR], U32),
        "xcb_create_window": ([PTR, c.c_uint8, U32, U32, c.c_int16, c.c_int16,
                               c.c_uint16, c.c_uint16, c.c_uint16, c.c_uint16, U32, U32, PTR], U32),
        "xcb_change_property": ([PTR, c.c_uint8, U32, U32, U32, c.c_uint8, U32, PTR], U32),
        "xcb_map_window": ([PTR, U32], U32), "xcb_flush": ([PTR], c.c_int),
        "xcb_destroy_window": ([PTR, U32], U32), "xcb_disconnect": ([PTR], None),
    }
    for name, (args, ret) in signatures.items():
        getattr(x, name).argtypes, getattr(x, name).restype = args, ret
    conn = x.xcb_connect(None, None)
    if x.xcb_connection_has_error(conn):
        raise RuntimeError("XCB connection failed")
    screen = x.xcb_setup_roots_iterator(x.xcb_get_setup(conn)).data.contents
    window = x.xcb_generate_id(conn)
    values = (U32 * 2)(screen.black, 0x20000)
    x.xcb_create_window(conn, screen.depth, window, screen.root, 80, 80, width, height,
                        0, 1, screen.visual, 2 | 2048, values)
    title = b"Reims Vulkan present probe"
    x.xcb_change_property(conn, 0, window, 39, 31, 8, len(title), title)
    x.xcb_map_window(conn, window)
    x.xcb_flush(conn)
    return x, conn, window


def probe(args):
    x, conn, window = xwindow(args.width, args.height)
    api = v.API()
    names = (c.c_char_p * 2)(b"VK_KHR_surface", b"VK_KHR_xcb_surface")
    app = v.App(s=0, name=b"reims-present-probe", api=1 << 22)
    info = v.Instance(s=1, app=c.pointer(app), extensions=2, extensionNames=c.cast(names, PTR))
    instance, surface, device, queue = PTR(), U64(), PTR(), PTR()
    api.call("vkCreateInstance", c.byref(info), PTR(), c.byref(instance))
    surface_info = XcbSurface(s=1000005000, connection=conn, window=window)
    api.call("vkCreateXcbSurfaceKHR", instance, c.byref(surface_info), PTR(), c.byref(surface))
    count = U32()
    api.call("vkEnumeratePhysicalDevices", instance, c.byref(count), PTR())
    devices = (PTR * count.value)()
    api.call("vkEnumeratePhysicalDevices", instance, c.byref(count), devices)
    selected = None
    for handle in devices:
        props = (U64 * 1024)()
        api.call("vkGetPhysicalDeviceProperties", PTR(handle), props, result=False)
        header = c.cast(props, c.POINTER(U32))
        name = c.string_at(c.addressof(props) + 20, 256).split(b"\0")[0].decode(errors="replace")
        if header[2] == args.vendor and selected is None:
            selected = PTR(handle)
            v.emit("selected-device", name=name, vendor=hex(header[2]), driver_version=header[1])
    if selected is None:
        raise RuntimeError("requested vendor unavailable; no fallback")
    api.call("vkGetPhysicalDeviceQueueFamilyProperties", selected, c.byref(count), PTR(), result=False)
    queues = (v.QueueProps * count.value)()
    api.call("vkGetPhysicalDeviceQueueFamilyProperties", selected, c.byref(count), queues, result=False)
    family = None
    for i, q in enumerate(queues):
        support = U32()
        api.call("vkGetPhysicalDeviceSurfaceSupportKHR", selected, U32(i), surface, c.byref(support))
        if q.flags & 1 and support.value:
            family = i
            break
    if family is None:
        raise RuntimeError("no graphics+present queue")
    priority = c.c_float(1)
    qinfo = v.QueueInfo(s=2, family=family, count=1, priorities=c.pointer(priority))
    ext = (c.c_char_p * 1)(b"VK_KHR_swapchain")
    dinfo = v.DeviceInfo(s=3, count=1, queues=c.pointer(qinfo), extensions=1, extensionNames=c.cast(ext, PTR))
    api.call("vkCreateDevice", selected, c.byref(dinfo), PTR(), c.byref(device))
    api.call("vkGetDeviceQueue", device, U32(family), U32(0), c.byref(queue), result=False)
    caps = Caps()
    api.call("vkGetPhysicalDeviceSurfaceCapabilitiesKHR", selected, surface, c.byref(caps))
    api.call("vkGetPhysicalDeviceSurfaceFormatsKHR", selected, surface, c.byref(count), PTR())
    formats = (Format * count.value)()
    api.call("vkGetPhysicalDeviceSurfaceFormatsKHR", selected, surface, c.byref(count), formats)
    fmt = next((f for f in formats if f.format in (37, 44)), formats[0])
    if not caps.usage & 2:
        raise RuntimeError("surface cannot accept transfer clear")
    width, height = caps.current
    if width == 0xffffffff:
        width, height = args.width, args.height
    v.emit("surface", width=width, height=height, format=fmt.format, usage=caps.usage)
    sinfo = Swapchain(s=1000001000, surface=surface.value,
                     count=min(caps.min + 1, caps.max) if caps.max else caps.min + 1,
                     format=fmt.format, space=fmt.space, extent=Extent(width, height), layers=1,
                     usage=2, transform=caps.currentTransform, composite=caps.composite & -caps.composite,
                     mode=2, clipped=1)
    swap, pool, fence, acquire_fence = U64(), U64(), U64(), U64()
    api.call("vkCreateSwapchainKHR", device, c.byref(sinfo), PTR(), c.byref(swap))
    api.call("vkGetSwapchainImagesKHR", device, swap, c.byref(count), PTR())
    images = (U64 * count.value)()
    api.call("vkGetSwapchainImagesKHR", device, swap, c.byref(count), images)
    pool_info = v.PoolInfo(s=39, family=family)
    api.call("vkCreateCommandPool", device, c.byref(pool_info), PTR(), c.byref(pool))
    allocation = v.CommandAllocation(s=40, pool=pool.value, count=count.value)
    commands = (PTR * count.value)()
    api.call("vkAllocateCommandBuffers", device, c.byref(allocation), commands)
    subrange = v.Range(1, 0, 1, 0, 1)
    for i, handle in enumerate(images):
        command = PTR(commands[i])
        begin = v.Begin(s=42)
        api.call("vkBeginCommandBuffer", command, c.byref(begin))
        barrier = v.ImageBarrier(s=45, dst=0x1000, old=0, new=7, srcQueue=0xffffffff,
                                dstQueue=0xffffffff, image=handle, range=subrange)
        api.call("vkCmdPipelineBarrier", command, U32(1), U32(0x1000), U32(0),
                 U32(0), PTR(), U32(0), PTR(), U32(1), c.byref(barrier), result=False)
        color = (c.c_float * 4)(0.1, 0.7, 0.3, 1)
        api.call("vkCmdClearColorImage", command, U64(handle), U32(7), color, U32(1), c.byref(subrange), result=False)
        barrier.src, barrier.dst, barrier.old, barrier.new = 0x1000, 0, 7, 1000001002
        api.call("vkCmdPipelineBarrier", command, U32(0x1000), U32(0x2000), U32(0),
                 U32(0), PTR(), U32(0), PTR(), U32(1), c.byref(barrier), result=False)
        api.call("vkEndCommandBuffer", command)
    finfo = v.FenceInfo(s=8)
    for handle in [fence, acquire_fence]:
        api.call("vkCreateFence", device, c.byref(finfo), PTR(), c.byref(handle))
    start = time.perf_counter_ns()
    for frame in range(args.frames):
        v.emit("frame-enter", frame=frame)
        index = U32()
        api.call("vkAcquireNextImageKHR", device, swap, U64(2_000_000_000), U64(0), acquire_fence, c.byref(index))
        api.call("vkWaitForFences", device, U32(1), c.byref(acquire_fence), U32(1), U64(2_000_000_000))
        command = PTR(commands[index.value])
        submit = v.Submit(s=4, commandCount=1, commands=c.pointer(command))
        api.call("vkQueueSubmit", queue, U32(1), c.byref(submit), fence)
        api.call("vkWaitForFences", device, U32(1), c.byref(fence), U32(1), U64(2_000_000_000))
        present = Present(s=1000001001, count=1, swaps=c.pointer(swap), indices=c.pointer(index))
        api.call("vkQueuePresentKHR", queue, c.byref(present))
        api.call("vkResetFences", device, U32(1), c.byref(fence))
        api.call("vkResetFences", device, U32(1), c.byref(acquire_fence))
        v.emit("frame-return", frame=frame)
    api.call("vkQueueWaitIdle", queue)
    v.emit("present-completed", frames=args.frames, duration_ns=time.perf_counter_ns()-start)
    for handle in [fence, acquire_fence]:
        api.call("vkDestroyFence", device, handle, PTR(), result=False)
    api.call("vkDestroyCommandPool", device, pool, PTR(), result=False)
    api.call("vkDestroySwapchainKHR", device, swap, PTR(), result=False)
    api.call("vkDestroyDevice", device, PTR(), result=False)
    api.call("vkDestroySurfaceKHR", instance, surface, PTR(), result=False)
    api.call("vkDestroyInstance", instance, PTR(), result=False)
    x.xcb_destroy_window(conn, window)
    x.xcb_disconnect(conn)
    v.emit("passed", scope="X11 transfer clear/present API completion; visible output verified separately")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vendor", type=lambda s: int(s, 0), required=True)
    parser.add_argument("--frames", type=int, default=180, choices=range(1, 10001))
    parser.add_argument("--width", type=int, default=960, choices=range(64, 3841))
    parser.add_argument("--height", type=int, default=540, choices=range(64, 2161))
    try:
        probe(parser.parse_args())
    except Exception as error:
        v.emit("failed", error=str(error))
        raise SystemExit(1)
