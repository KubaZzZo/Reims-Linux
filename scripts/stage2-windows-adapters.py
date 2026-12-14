#!/usr/bin/env python3
"""Read-only Vulkan/DXGI LUID to logical display and physical PnP correlation.

Run 64-bit Python 3 on Windows. JSON goes to stdout. LUIDs use native eight-byte hex
matching vulkan-devices.py and are boot-local. No device selection/deduplication.
DisplayConfig names the logical adapter; D3DKMT PnP names its physical backing.
Registry access is KEY_READ. No device creation or configuration changes.

ABI source (enum values contain gaps, do not infer from documentation order)
https://github.com/microsoft/win32metadata/blob/main/generation/WinSDK/RecompiledIdlHeaders/shared/d3dkmthk.h
https://learn.microsoft.com/windows/win32/api/wingdi/ns-wingdi-displayconfig_adapter_name
"""
import ctypes as c
import datetime
import importlib.util
import json
import pathlib
import re
import sys
import uuid

U = c.c_uint32
I = c.c_int32
P = c.c_void_p


class Luid(c.Structure):
    _fields_ = [('low', U), ('high', I)]


class Open(c.Structure):
    _fields_ = [('luid', Luid), ('handle', U)]


class Query(c.Structure):
    _fields_ = [('handle', U), ('kind', U), ('data', P), ('size', U)]


class PhysicalPnp(c.Structure):
    _fields_ = [('index', U), ('kind', U), ('dest', P), ('length', c.POINTER(U))]


class AdapterName(c.Structure):
    _fields_ = [('kind', U), ('size', U), ('luid', Luid), ('id', U),
                ('path', c.c_wchar * 128)]


class AdapterDesc(c.Structure):
    _fields_ = [('description', c.c_wchar * 128), ('vendor', U), ('device', U),
                ('subsystem', U), ('revision', U), ('video_memory', c.c_size_t),
                ('system_memory', c.c_size_t), ('shared_memory', c.c_size_t),
                ('luid', Luid), ('flags', U)]


TYPE_FLAGS = ('RenderSupported', 'DisplaySupported', 'SoftwareDevice', 'PostDevice',
              'HybridDiscrete', 'HybridIntegrated', 'IndirectDisplayDevice',
              'Paravirtualized', 'ACGSupported', 'SupportSetTimingsFromVidPn',
              'Detachable', 'ComputeOnly', 'Prototype', 'RuntimePowerManagement',
              'TestOnly', 'SingleAdapterHybridMode')


def status_hex(status):
    return f'0x{status & 0xffffffff:08x}'


def parse_luid(value):
    if not re.fullmatch('[0-9a-fA-F]{16}', value):
        raise ValueError('expected eight native LUID bytes in hex')
    return Luid.from_buffer_copy(bytes.fromhex(value))


def display_instance(path):
    match = re.fullmatch(r'\\\\\?\\([^#]+)#([^#]+)#([^#]+)#\{[0-9a-fA-F-]{36}\}', path)
    return '\\'.join(match.groups()) if match else None


def physical_instance(key):
    match = re.fullmatch(r'\\REGISTRY\\MACHINE\\SYSTEM\\[^\\]+\\Enum\\'
                         r'([^\\]+\\[^\\]+\\[^\\]+)\\Device Parameters', key, re.I)
    return match[1] if match else None


def pnp_metadata(instance):
    import winreg
    result = dict(instance=instance, values={}, driver_values={}, errors=[])

    def read(path, names, target):
        try:
            with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, path, 0, winreg.KEY_READ) as key:
                for name in names:
                    try:
                        target[name] = winreg.QueryValueEx(key, name)[0]
                    except FileNotFoundError:
                        pass
        except OSError as error:
            result['errors'].append(str(error))

    read('SYSTEM\\CurrentControlSet\\Enum\\' + instance,
         ('DeviceDesc', 'FriendlyName', 'Mfg', 'Service', 'Driver', 'ClassGUID'), result['values'])
    driver = result['values'].get('Driver', '')
    if re.fullmatch(r'\{[0-9a-fA-F-]{36}\}\\[0-9]{4}', driver):
        read('SYSTEM\\CurrentControlSet\\Control\\Class\\' + driver,
             ('ProviderName', 'DriverDesc', 'DriverVersion', 'InfPath', 'MatchingDeviceId'),
             result['driver_values'])
    return result


def kernel_adapter(gdi, luid):
    opened = Open(luid=parse_luid(luid))
    status = gdi.D3DKMTOpenAdapterFromLuid(c.byref(opened))
    result = dict(open_status=status_hex(status))
    if status != 0:
        return result

    def query(kind, data):
        info = Query(opened.handle, kind, c.addressof(data), c.sizeof(data))
        return gdi.D3DKMTQueryAdapterInfo(c.byref(info))

    try:
        address = (U * 3)()
        status = query(6, address)  # KMTQAITYPE_ADAPTERADDRESS
        result['address'] = dict(status=status_hex(status))
        if status == 0:
            result['address'].update(raw=list(address), valid_pci=address[0] != 0xffffffff
                                     and address[1] < 32 and address[2] < 8)
        flags = U()
        status = query(15, flags)  # KMTQAITYPE_ADAPTERTYPE; value 14 is reserved
        result['type'] = dict(status=status_hex(status))
        if status == 0:
            result['type'].update(raw=flags.value, flags={name: bool(flags.value & (1 << bit))
                                  for bit, name in enumerate(TYPE_FLAGS)})
        count = U()
        status = query(30, count)  # KMTQAITYPE_PHYSICALADAPTERCOUNT
        result['physical_count'] = dict(status=status_hex(status))
        result['physical'] = []
        if status == 0:
            result['physical_count']['value'] = count.value
            if count.value > 64:
                result['physical_count']['error'] = 'count exceeds safety bound 64'
                return result
            for index in range(count.value):
                for kind, label in ((0, 'hardware'), (1, 'software')):
                    buffer = c.create_unicode_buffer(32768)
                    length = U(len(buffer))
                    data = PhysicalPnp(index, kind, c.addressof(buffer), c.pointer(length))
                    status = query(41, data)  # KMTQAITYPE_PHYSICALADAPTERPNPKEY
                    entry = dict(index=index, key_type=label, status=status_hex(status),
                                 returned_chars=length.value)
                    if status == 0 and length.value <= len(buffer):
                        entry.update(key=buffer.value, instance=physical_instance(buffer.value))
                    elif status == 0:
                        entry['error'] = 'returned length exceeds buffer'
                    result['physical'].append(entry)
    finally:
        result['close_status'] = status_hex(gdi.D3DKMTCloseAdapter(c.byref(U(opened.handle))))
    return result


def display_adapter(user, luid, metadata=pnp_metadata):
    data = AdapterName(kind=4, size=c.sizeof(AdapterName), luid=parse_luid(luid))
    status = user.DisplayConfigGetDeviceInfo(c.byref(data))
    result = dict(win32_status=status)
    if status == 0:
        result.update(path=data.path, instance=display_instance(data.path))
        if result['instance']:
            result['pnp'] = metadata(result['instance'])
    return result


def com_method(obj, slot, result, *args):
    table = c.cast(obj, c.POINTER(c.POINTER(P))).contents
    return c.WINFUNCTYPE(result, P, *args)(table[slot])


def enumerate_dxgi():
    library = c.WinDLL('dxgi')
    create = library.CreateDXGIFactory1
    create.argtypes, create.restype = [P, c.POINTER(P)], I
    iid = (c.c_ubyte * 16).from_buffer_copy(uuid.UUID('770aae78-f26f-4dba-a829-253c83d1b387').bytes_le)
    factory = P()
    status = create(c.byref(iid), c.byref(factory))
    result = dict(create_status=status_hex(status), adapters=[])
    if status != 0:
        return result
    try:
        enum = com_method(factory, 12, I, U, c.POINTER(P))  # IDXGIFactory1.EnumAdapters1
        for index in range(256):
            adapter = P()
            status = enum(factory, index, c.byref(adapter))
            if status != 0:
                result['enum_status'] = status_hex(status)
                break  # Includes normal DXGI_ERROR_NOT_FOUND 0x887a0002.
            try:
                desc = AdapterDesc()
                status = com_method(adapter, 10, I, c.POINTER(AdapterDesc))(
                    adapter, c.byref(desc))  # IDXGIAdapter1.GetDesc1
                row = dict(index=index, status=status_hex(status))
                if status == 0:
                    row.update(luid=bytes(desc.luid).hex(), name=desc.description,
                               vendor=hex(desc.vendor), device=hex(desc.device), flags=desc.flags)
                result['adapters'].append(row)
            finally:
                com_method(adapter, 2, U)(adapter)
        else:
            result['error'] = 'adapter count exceeds safety bound 256'
    finally:
        com_method(factory, 2, U)(factory)
    return result


def correlate(vulkan, dxgi):
    # Preserve duplicates and expose ambiguity instead of choosing the first entry.
    return [dict(vulkan=row, dxgi_matches=[item for item in dxgi
                if row.get('luid') and row['luid'] == item.get('luid')]) for row in vulkan]


def collect():
    if sys.platform != 'win32' or c.sizeof(P) != 8:
        raise RuntimeError('64-bit Python on Windows is required for this SDK ABI')
    gdi = c.WinDLL('gdi32')
    for name, argument in (('D3DKMTOpenAdapterFromLuid', Open),
                           ('D3DKMTQueryAdapterInfo', Query), ('D3DKMTCloseAdapter', U)):
        function = getattr(gdi, name)
        function.argtypes, function.restype = [c.POINTER(argument)], I
    user = c.WinDLL('user32')
    user.DisplayConfigGetDeviceInfo.argtypes = [c.POINTER(AdapterName)]
    user.DisplayConfigGetDeviceInfo.restype = I
    result = dict(schema=1, started_utc=datetime.datetime.now(datetime.timezone.utc).isoformat(),
                  luid_encoding='native 8 bytes, boot-local', errors=[])
    dxgi = enumerate_dxgi()
    result['dxgi'] = dxgi
    spec = importlib.util.spec_from_file_location('vulkan_devices',
                                                pathlib.Path(__file__).with_name('vulkan-devices.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    try:
        vulkan = module.enumerate_devices()
    except (OSError, RuntimeError) as error:
        vulkan = []
        result['errors'].append('Vulkan enumeration failed: ' + str(error))
    result['vulkan'] = correlate(vulkan, dxgi['adapters'])
    identities = dict.fromkeys(row['luid'] for row in vulkan + dxgi['adapters'] if row.get('luid'))
    result['adapters'] = [dict(luid=luid, kernel=kernel_adapter(gdi, luid),
                               display=display_adapter(user, luid)) for luid in identities]
    result['finished_utc'] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    return result


if __name__ == '__main__':
    try:
        print(json.dumps(collect(), indent=2))
    except (OSError, RuntimeError) as error:
        print(json.dumps(dict(error=str(error))), file=sys.stderr)
        sys.exit(1)
