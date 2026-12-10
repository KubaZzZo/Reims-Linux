#!/usr/bin/env python3
"""Bounded, offscreen Vulkan clear/readback probe (stdlib only).

Runs on the Windows host and Linux guest. JSONL is flushed before and after
each API call, so the last unmatched enter identifies a blocking API. A
supervisor must enforce a process deadline: an ICD can ignore Vulkan timeouts.
This proves image execution/readback, not WSI, presentation or frame pacing.
"""
import argparse
import ctypes as c
import json
import os
import sys
import threading
import time

sys.dont_write_bytecode = True

U32, U64, PTR = c.c_uint32, c.c_uint64, c.c_void_p


def struct(name, fields):
    return type(name, (c.Structure,), {"_fields_": fields})


App = struct("App", [("s", U32), ("next", PTR), ("name", c.c_char_p),
                     ("version", U32), ("engine", c.c_char_p),
                     ("engineVersion", U32), ("api", U32)])
Instance = struct("Instance", [("s", U32), ("next", PTR), ("flags", U32),
                               ("app", c.POINTER(App)), ("layers", U32),
                               ("layerNames", PTR), ("extensions", U32), ("extensionNames", PTR)])
QueueInfo = struct("QueueInfo", [("s", U32), ("next", PTR), ("flags", U32),
                                ("family", U32), ("count", U32), ("priorities", c.POINTER(c.c_float))])
DeviceInfo = struct("DeviceInfo", [("s", U32), ("next", PTR), ("flags", U32),
                                  ("count", U32), ("queues", c.POINTER(QueueInfo)),
                                  ("layers", U32), ("layerNames", PTR), ("extensions", U32),
                                  ("extensionNames", PTR), ("features", PTR)])
QueueProps = struct("QueueProps", [("flags", U32), ("count", U32), ("timestampBits", U32), ("granularity", U32 * 3)])
MemoryType = struct("MemoryType", [("flags", U32), ("heap", U32)])
MemoryHeap = struct("MemoryHeap", [("size", U64), ("flags", U32)])
MemoryProps = struct("MemoryProps", [("count", U32), ("types", MemoryType * 32),
                                    ("heapCount", U32), ("heaps", MemoryHeap * 16)])
Extension = struct("Extension", [("name", c.c_char * 256), ("version", U32)])
ImageInfo = struct("ImageInfo", [("s", U32), ("next", PTR), ("flags", U32),
                                ("type", U32), ("format", U32), ("extent", U32 * 3),
                                ("mips", U32), ("layers", U32), ("samples", U32),
                                ("tiling", U32), ("usage", U32), ("sharing", U32),
                                ("familyCount", U32), ("families", PTR), ("layout", U32)])
BufferInfo = struct("BufferInfo", [("s", U32), ("next", PTR), ("flags", U32),
                                  ("size", U64), ("usage", U32), ("sharing", U32),
                                  ("familyCount", U32), ("families", PTR)])
Requirements = struct("Requirements", [("size", U64), ("alignment", U64), ("types", U32)])
Allocation = struct("Allocation", [("s", U32), ("next", PTR), ("size", U64), ("type", U32)])
PoolInfo = struct("PoolInfo", [("s", U32), ("next", PTR), ("flags", U32), ("family", U32)])
CommandAllocation = struct("CommandAllocation", [("s", U32), ("next", PTR), ("pool", U64), ("level", U32), ("count", U32)])
Begin = struct("Begin", [("s", U32), ("next", PTR), ("flags", U32), ("inheritance", PTR)])
Range = struct("Range", [("aspect", U32), ("baseMip", U32), ("mips", U32), ("baseLayer", U32), ("layers", U32)])
ImageBarrier = struct("ImageBarrier", [("s", U32), ("next", PTR), ("src", U32), ("dst", U32),
                                      ("old", U32), ("new", U32), ("srcQueue", U32),
                                      ("dstQueue", U32), ("image", U64), ("range", Range)])
BufferBarrier = struct("BufferBarrier", [("s", U32), ("next", PTR), ("src", U32), ("dst", U32),
                                        ("srcQueue", U32), ("dstQueue", U32), ("buffer", U64),
                                        ("offset", U64), ("size", U64)])
Copy = struct("Copy", [("offset", U64), ("rowLength", U32), ("height", U32),
                      ("aspect", U32), ("mip", U32), ("baseLayer", U32), ("layers", U32),
                      ("imageOffset", c.c_int32 * 3), ("extent", U32 * 3)])
FenceInfo = struct("FenceInfo", [("s", U32), ("next", PTR), ("flags", U32)])
Submit = struct("Submit", [("s", U32), ("next", PTR), ("waitCount", U32), ("waits", PTR),
                          ("stages", PTR), ("commandCount", U32), ("commands", c.POINTER(PTR)),
                          ("signalCount", U32), ("signals", PTR)])


def emit(event, **fields):
    print(json.dumps(dict(event=event, unix_ns=time.time_ns(), monotonic_ns=time.perf_counter_ns(),
                          pid=os.getpid(), tid=threading.get_native_id(), **fields)), flush=True)


class API:
    def __init__(self):
        self.lib = c.WinDLL("vulkan-1.dll") if os.name == "nt" else c.CDLL("libvulkan.so.1")

    def call(self, name, *args, result=True):
        fn = getattr(self.lib, name)
        # Explicit argument types preserve 64-bit handles and pointers.
        fn.argtypes = [type(a) if isinstance(a, c._SimpleCData) else
                       c.c_char_p if isinstance(a, bytes) else PTR for a in args]
        fn.restype = c.c_int32 if result else None
        emit("enter", api=name)
        start = time.perf_counter_ns()
        ret = fn(*args)
        emit("return", api=name, result=ret, duration_ns=time.perf_counter_ns() - start)
        if result and ret != 0:
            raise RuntimeError(f"{name}: VkResult={ret}")
        return ret


def probe(vendor, frames, width=64, height=64, memory_flags=6):
    api = API()
    instance = PTR()
    app = App(s=0, name=b"reims-offscreen-probe", api=1 << 22)
    info = Instance(s=1, app=c.pointer(app))
    api.call("vkCreateInstance", c.byref(info), PTR(), c.byref(instance))
    count = U32()
    api.call("vkEnumeratePhysicalDevices", instance, c.byref(count), PTR())
    devices = (PTR * count.value)()
    api.call("vkEnumeratePhysicalDevices", instance, c.byref(count), devices)
    selected = None
    for handle in devices:
        # VkPhysicalDeviceProperties is larger than its fixed header. Keep a
        # generously sized, aligned opaque tail rather than guessing limits ABI.
        props = (U64 * 1024)()
        api.call("vkGetPhysicalDeviceProperties", PTR(handle), props, result=False)
        header = c.cast(props, c.POINTER(U32))
        name = c.string_at(c.addressof(props) + 20, 256).split(b"\0")[0].decode(errors="replace")
        emit("physical-device", vendor=hex(header[2]), device=hex(header[3]),
             name=name, api_version=header[0], driver_version=header[1])
        if header[2] == vendor and selected is None:
            selected = PTR(handle)
    if selected is None:
        raise RuntimeError(f"requested vendor {vendor:#x} unavailable; no fallback")
    count = U32()
    api.call("vkEnumerateDeviceExtensionProperties", selected, PTR(), c.byref(count), PTR())
    extensions = (Extension * count.value)()
    api.call("vkEnumerateDeviceExtensionProperties", selected, PTR(), c.byref(count), extensions)
    emit("extensions", names=[e.name.decode() for e in extensions])
    memory = MemoryProps()
    api.call("vkGetPhysicalDeviceMemoryProperties", selected, c.byref(memory), result=False)
    emit("memory-types", types=[dict(index=i, flags=memory.types[i].flags, heap=memory.types[i].heap)
                                for i in range(memory.count)])
    api.call("vkGetPhysicalDeviceQueueFamilyProperties", selected, c.byref(count), PTR(), result=False)
    queues = (QueueProps * count.value)()
    api.call("vkGetPhysicalDeviceQueueFamilyProperties", selected, c.byref(count), queues, result=False)
    family = next(i for i, q in enumerate(queues) if q.count and q.flags & 1)
    priority = c.c_float(1)
    queue_info = QueueInfo(s=2, family=family, count=1, priorities=c.pointer(priority))
    device_info = DeviceInfo(s=3, count=1, queues=c.pointer(queue_info))
    device, queue = PTR(), PTR()
    api.call("vkCreateDevice", selected, c.byref(device_info), PTR(), c.byref(device))
    api.call("vkGetDeviceQueue", device, U32(family), U32(0), c.byref(queue), result=False)
    image, buffer = U64(), U64()
    size = width * height * 4
    image_info = ImageInfo(s=14, type=1, format=37, extent=(U32 * 3)(width, height, 1),
                           mips=1, layers=1, samples=1, usage=3)
    api.call("vkCreateImage", device, c.byref(image_info), PTR(), c.byref(image))
    buffer_info = BufferInfo(s=12, size=size, usage=2)
    api.call("vkCreateBuffer", device, c.byref(buffer_info), PTR(), c.byref(buffer))
    allocations = []
    for obj, kind, flags in [(image, "Image", 0), (buffer, "Buffer", memory_flags)]:
        requirements = Requirements()
        api.call(f"vkGet{kind}MemoryRequirements", device, obj, c.byref(requirements), result=False)
        index = next(i for i in range(memory.count) if requirements.types & (1 << i)
                     and memory.types[i].flags & flags == flags)
        emit("allocation", kind=kind, memory_type=index, flags=memory.types[index].flags,
             size=requirements.size)
        alloc = Allocation(s=5, size=requirements.size, type=index)
        handle = U64()
        api.call("vkAllocateMemory", device, c.byref(alloc), PTR(), c.byref(handle))
        allocations.append(handle)
        api.call(f"vkBind{kind}Memory", device, obj, handle, U64(0))
    pool, command, fence = U64(), PTR(), U64()
    pool_info = PoolInfo(s=39, family=family)
    api.call("vkCreateCommandPool", device, c.byref(pool_info), PTR(), c.byref(pool))
    command_info = CommandAllocation(s=40, pool=pool.value, count=1)
    api.call("vkAllocateCommandBuffers", device, c.byref(command_info), c.byref(command))
    begin = Begin(s=42)
    api.call("vkBeginCommandBuffer", command, c.byref(begin))
    subrange = Range(1, 0, 1, 0, 1)
    barrier = ImageBarrier(s=45, dst=0x1000, old=0, new=7,
                           srcQueue=0xffffffff, dstQueue=0xffffffff, image=image.value, range=subrange)
    api.call("vkCmdPipelineBarrier", command, U32(1), U32(0x1000), U32(0),
             U32(0), PTR(), U32(0), PTR(), U32(1), c.byref(barrier), result=False)
    color = (c.c_float * 4)(1, 0, 0, 1)
    api.call("vkCmdClearColorImage", command, image, U32(7), color, U32(1), c.byref(subrange), result=False)
    barrier.src, barrier.dst, barrier.old, barrier.new = 0x1000, 0x800, 7, 6
    api.call("vkCmdPipelineBarrier", command, U32(0x1000), U32(0x1000), U32(0),
             U32(0), PTR(), U32(0), PTR(), U32(1), c.byref(barrier), result=False)
    region = Copy(aspect=1, layers=1, extent=(U32 * 3)(width, height, 1))
    api.call("vkCmdCopyImageToBuffer", command, image, U32(6), buffer, U32(1), c.byref(region), result=False)
    host_barrier = BufferBarrier(s=44, src=0x1000, dst=0x2000, srcQueue=0xffffffff,
                                 dstQueue=0xffffffff, buffer=buffer.value, size=size)
    api.call("vkCmdPipelineBarrier", command, U32(0x1000), U32(0x4000), U32(0),
             U32(0), PTR(), U32(1), c.byref(host_barrier), U32(0), PTR(), result=False)
    api.call("vkEndCommandBuffer", command)
    fence_info = FenceInfo(s=8)
    api.call("vkCreateFence", device, c.byref(fence_info), PTR(), c.byref(fence))
    submit = Submit(s=4, commandCount=1, commands=c.pointer(command))
    mapped = PTR()
    api.call("vkMapMemory", device, allocations[1], U64(0), U64(size), U32(0), c.byref(mapped))
    expected = bytes([255, 0, 0, 255]) * (width * height)
    for frame in range(frames):
        # UNDEFINED discards prior contents on every execution; each submission
        # clears and copies the image again, then checks every pixel after fence.
        api.call("vkQueueSubmit", queue, U32(1), c.byref(submit), fence)
        api.call("vkWaitForFences", device, U32(1), c.byref(fence), U32(1), U64(2_000_000_000))
        copy_start = time.perf_counter_ns()
        pixels = c.string_at(mapped, size)
        copy_ns = time.perf_counter_ns() - copy_start
        if pixels != expected:
            raise RuntimeError(f"frame {frame}: incorrect image readback")
        emit("image-verified", frame=frame, pixels=width * height, rgba=[255, 0, 0, 255],
             cpu_readback_ns=copy_ns)
        api.call("vkResetFences", device, U32(1), c.byref(fence))
    api.call("vkUnmapMemory", device, allocations[1], result=False)
    for kind, handle in [("Fence", fence), ("CommandPool", pool), ("Image", image), ("Buffer", buffer)]:
        api.call(f"vkDestroy{kind}", device, handle, PTR(), result=False)
    for handle in allocations:
        api.call("vkFreeMemory", device, handle, PTR(), result=False)
    api.call("vkDestroyDevice", device, PTR(), result=False)
    api.call("vkDestroyInstance", instance, PTR(), result=False)
    emit("passed", frames=frames, scope="offscreen transfer clear and full image readback; no WSI or graphics pipeline")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vendor", type=lambda s: int(s, 0), required=True)
    parser.add_argument("--frames", type=int, default=180, choices=range(1, 10001))
    parser.add_argument("--width", type=int, default=64, choices=range(64, 3841))
    parser.add_argument("--height", type=int, default=64, choices=range(64, 2161))
    parser.add_argument("--memory-flags", type=lambda s: int(s, 0), default=6,
                        help="6=HOST_VISIBLE|COHERENT; 14 also requires HOST_CACHED")
    options = parser.parse_args()
    try:
        probe(options.vendor, options.frames, options.width, options.height, options.memory_flags)
    except Exception as error:
        emit("failed", error=str(error))
        sys.exit(1)
