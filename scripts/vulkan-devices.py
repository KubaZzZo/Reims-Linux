#!/usr/bin/env python3
"""Read Vulkan identities without creating a device or changing GPU preference.

UUIDs may collide (Mesa Venus hashes vendor/device and clears LUID). Never
deduplicate these entries or persist an enumeration index as device identity.
Requires vulkan-probe.py alongside this file; uses only the standard library.
"""
import argparse
import ctypes as c
import importlib.util
import json
import pathlib
import uuid


def select_device(devices, *, name=None, device_uuid=None, vendor=None, device=None, luid=None):
    if not any(x is not None for x in (name, device_uuid, vendor, device, luid)):
        raise ValueError('at least one device identity filter is required')
    matches = [d for d in devices
               if (name is None or name in d['name'])
               and (device_uuid is None or d['uuid'].lower() == device_uuid.lower())
               and (vendor is None or int(d['vendor'], 0) == vendor)
               and (device is None or int(d['device'], 0) == device)
               and (luid is None or d.get('luid') == luid.lower())]
    if not matches:
        raise ValueError('requested Vulkan identity unavailable; no fallback')
    if len(matches) != 1:
        raise ValueError('ambiguous Vulkan identity; matching entries: '+json.dumps(matches))
    return matches[0]


def enumerate_devices():
    spec = importlib.util.spec_from_file_location('offscreen', pathlib.Path(__file__).with_name('vulkan-probe.py'))
    v = importlib.util.module_from_spec(spec); spec.loader.exec_module(v)
    api = v.API()
    def call(name, *args, returns=True):
        fn = getattr(api.lib, name)
        fn.argtypes = [type(a) if isinstance(a,c._SimpleCData) else v.PTR for a in args]
        fn.restype = c.c_int32 if returns else None
        result = fn(*args)
        if returns and result not in (0, 5):
            raise RuntimeError(f'{name}: VkResult={result}')
        return result
    ident_type = v.struct('Identity', [('s',v.U32),('next',v.PTR),('device',c.c_ubyte*16),
        ('driver',c.c_ubyte*16),('luid',c.c_ubyte*8),('node',v.U32),('luidValid',v.U32)])
    props_type = v.struct('Properties', [('s',v.U32),('next',v.PTR),('props',v.U64*1024)])
    app = v.App(s=0,name=b'reims-device-identity',api=(1<<22)|(1<<12))
    info = v.Instance(s=1,app=c.pointer(app))
    instance = v.PTR()
    call('vkCreateInstance',c.byref(info),v.PTR(),c.byref(instance))
    try:
        for _ in range(3):
            count = v.U32()
            call('vkEnumeratePhysicalDevices',instance,c.byref(count),v.PTR())
            if count.value > 256:
                raise RuntimeError('unexpected physical-device count')
            handles = (v.PTR*count.value)()
            if call('vkEnumeratePhysicalDevices',instance,c.byref(count),handles)==0:
                break
        else:
            raise RuntimeError('physical-device enumeration kept changing')
        rows=[]
        for i,handle in enumerate(list(handles)[:count.value]):
            ident=ident_type(s=1000071004)
            props=props_type(s=1000059001,next=c.cast(c.pointer(ident),v.PTR))
            call('vkGetPhysicalDeviceProperties2',v.PTR(handle),c.byref(props),returns=False)
            header=c.cast(props.props,c.POINTER(v.U32))
            rows.append(dict(index=i,vendor=hex(header[2]),device=hex(header[3]),
                name=c.string_at(c.addressof(props.props)+20,256).split(b'\0')[0].decode(errors='replace'),
                uuid=str(uuid.UUID(bytes=bytes(ident.device))),driver_uuid=str(uuid.UUID(bytes=bytes(ident.driver))),
                luid=bytes(ident.luid).hex() if ident.luidValid else None,node_mask=ident.node))
        return rows
    finally:
        call('vkDestroyInstance',instance,v.PTR(),returns=False)


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--name')
    parser.add_argument('--uuid')
    parser.add_argument('--vendor',type=lambda s:int(s,0))
    parser.add_argument('--device',type=lambda s:int(s,0))
    parser.add_argument('--luid')
    args=parser.parse_args()
    rows=enumerate_devices()
    result=dict(devices=rows)
    if any(value is not None for value in vars(args).values()):
        result['selected']=select_device(rows,name=args.name,device_uuid=args.uuid,vendor=args.vendor,device=args.device,luid=args.luid)
    print(json.dumps(result,indent=2))
