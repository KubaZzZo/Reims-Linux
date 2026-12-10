#!/usr/bin/env bash
# Run inside the active installed desktop as its user. No package installs or reboot.
set -euo pipefail
export LC_ALL=C
[[ $EUID != 0 ]] || { echo 'Run as the desktop user' >&2; exit 2; }
out=${1:?Usage: bash stage2-guest.sh NEW_OUTPUT_DIRECTORY [label]}
label=${2:-unknown}
[[ ! -e $out ]] || { echo 'Output already exists; refusing overwrite' >&2; exit 2; }
mkdir -m 700 -- "$out"
python3 - "$out" "$label" <<'PY'
import datetime,json,os,pathlib,shutil,subprocess,sys
out=pathlib.Path(sys.argv[1])
context=dict(label=sys.argv[2],utc=datetime.datetime.now(datetime.timezone.utc).isoformat(),uid=os.geteuid(),boot_id=pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip(),environment={k:v for k,v in os.environ.items() if k in ('DISPLAY','WAYLAND_DISPLAY','XDG_SESSION_TYPE','XDG_CURRENT_DESKTOP','DESKTOP_SESSION','XAUTHORITY') or k.startswith(('MESA_','LIBGL_','VK_','DRI_'))})
(out/'context.json').write_text(json.dumps(context,indent=2))
probes=[('os',['uname','-a']),('release',['cat','/etc/os-release']),('root',['findmnt','--json','/']),('session',['loginctl','show-session',os.environ.get('XDG_SESSION_ID','self')]),('resolution',['xrandr','--current']),('monitors',['xrandr','--listmonitors']),('glxinfo',['glxinfo','-B']),('eglinfo',['eglinfo','-B']),('vulkan-summary',['vulkaninfo','--summary']),('vulkan-full',['vulkaninfo']),('drm',['sh','-c','ls -l /dev/dri; for f in /sys/class/drm/card*/device/uevent; do echo "$f"; cat "$f"; done']),('compositors',['sh','-c','ps -eo pid,comm,args | grep -E "gnome-shell|kwin|xfwm4|Xorg|Xwayland"']),('packages',['dpkg-query','-W','gnome-shell','mutter','kwin-x11','kwin-wayland','xfwm4','mesa-vulkan-drivers','libgl1-mesa-dri','firefox','chromium-browser']),('kwin',['qdbus','org.kde.KWin','/KWin','supportInformation'])]
results=[]
for name,args in probes:
    try:
        p=subprocess.run(args,capture_output=True,text=True,errors='replace',timeout=45)
        (out/(name+'.txt')).write_text(p.stdout+'\n--- STDERR ---\n'+p.stderr)
        results.append(dict(probe=name,command=args,exit_code=p.returncode))
    except (OSError,subprocess.TimeoutExpired) as e:
        (out/(name+'.txt')).write_text(str(e))
        results.append(dict(probe=name,command=args,error=str(e)))
(out/'probes.json').write_text(json.dumps(results,indent=2))
print(json.dumps(dict(output=str(out),context=context,probes=results)))
PY
