#!/usr/bin/env python3
"""Pair raw guest VirtIO events and timestamped QEMU fences by identity.

QEMU must use -msg timestamp=on, -D <file> and enable virtio_gpu_fence*.
Guest perf script must include virtio_gpu:virtio_gpu_cmd_queue/response.
Reports durations within each clock. It never assumes synchronized wall clocks,
interprets a host fence duration as pure GPU time, or drops unmatched events.
"""
import argparse
import datetime
import json
import math
import pathlib
import re

GUEST = re.compile(r'\s*(.*?)\s+(\d+)\s+\[(\d+)\]\s+(\d+\.\d+):\s+virtio_gpu:virtio_gpu_cmd_(queue|response):\s*(.*)')
HOST = re.compile(r'(\S+) virtio_gpu_fence_(ctrl|resp) fence (0x[0-9a-f]+)')


def distribution(values):
    values = sorted(values)
    if not values:
        return dict(count=0)
    return dict(count=len(values), p50_ms=values[math.ceil(len(values)*.5)-1],
        p95_ms=values[math.ceil(len(values)*.95)-1],p99_ms=values[math.ceil(len(values)*.99)-1],max_ms=values[-1])


def parse_guest(lines):
    pending, commands, issues = {}, [], []
    for number,line in enumerate(lines,1):
        if 'LOST' in line or 'lost samples' in line.lower():
            issues.append(dict(line=number,reason='lost events',raw=line.strip()))
        m=GUEST.match(line)
        if not m:
            continue
        comm,pid,cpu,seconds,kind,body=m.groups()
        fields=dict(re.findall(r'(\w+)=(\S+)',body))
        key=tuple(fields[k] for k in ('vdev','vq','seqno'))
        now=int(round(float(seconds)*1e9))
        if kind=='queue':
            if key in pending:
                issues.append(dict(line=number,reason='duplicate outstanding sequence',key=key))
                continue
            pending[key]=dict(start_ns=now,comm=comm,pid=int(pid),cpu=int(cpu),fields=fields)
        elif key in pending:
            row=pending.pop(key)
            row.update(end_ns=now,duration_ms=(now-row['start_ns'])/1e6)
            if row['duration_ms']<0:
                issues.append(dict(line=number,reason='backwards guest time',key=key))
            else:commands.append(row)
        else:
            issues.append(dict(line=number,reason='response without queue',key=key))
    return dict(commands=commands,unmatched=list(pending.values()),issues=issues)


def parse_host(lines):
    pending, fences, issues = {}, [], []
    for number,line in enumerate(lines,1):
        if 'virtio_gpu_fence_' not in line:
            continue
        m=HOST.match(line)
        if not m:
            issues.append(dict(line=number,reason='missing timestamp or unsupported fence format',raw=line.strip()))
            continue
        date,kind,ident=m.groups()
        dt=datetime.datetime.fromisoformat(date.replace('Z','+00:00'))
        if dt.utcoffset() is None:
            raise ValueError('QEMU timestamp missing timezone')
        epoch=datetime.datetime(1970,1,1,tzinfo=datetime.timezone.utc)
        delta=dt-epoch
        now=(delta.days*86400+delta.seconds)*1_000_000_000+delta.microseconds*1000
        ident=int(ident,16)
        if kind=='ctrl':
            if ident in pending:
                issues.append(dict(line=number,reason='duplicate outstanding fence id',fence=ident))
                continue
            pending[ident]=now
        elif ident in pending:
            start=pending.pop(ident)
            if now<start:
                issues.append(dict(line=number,reason='backwards host time',fence=ident))
            else:fences.append(dict(fence=ident,start_ns=start,end_ns=now,duration_ms=(now-start)/1e6))
        else:issues.append(dict(line=number,reason='fence response without control',fence=ident))
    return dict(fences=fences,unmatched=[dict(fence=k,start_ns=v) for k,v in pending.items()],issues=issues)


def correlate(guest,host):
    by_id={}
    for fence in host['fences']:
        by_id.setdefault(fence['fence'],[]).append(fence)
    rows=[]
    for command in guest['commands']:
        # Unfenced commands carry fence_id=0. They cannot be joined to fence 0.
        if not int(command['fields']['flags'],0)&1:
            continue
        matches=by_id.get(int(command['fields']['fence_id'],0),[])
        row=dict(command)
        row['host_matches']=matches
        row['join_status']='unique' if len(matches)==1 else 'missing' if not matches else 'ambiguous-reused-id'
        if len(matches)==1:
            row['outside_host_fence_ms']=command['duration_ms']-matches[0]['duration_ms']
        rows.append(row)
    return rows


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--guest',type=pathlib.Path,required=True)
    p.add_argument('--host',type=pathlib.Path,required=True)
    p.add_argument('--output',type=pathlib.Path,required=True)
    args=p.parse_args()
    with args.guest.open(encoding='utf-8') as f:guest=parse_guest(f)
    with args.host.open(encoding='utf-8') as f:host=parse_host(f)
    rows=correlate(guest,host)
    result=dict(schema=1,guest=guest,host=host,joined=rows,
        guest_duration=distribution([x['duration_ms'] for x in guest['commands']]),
        host_duration=distribution([x['duration_ms'] for x in host['fences']]),
        limitation='single VM boot/device trace; identities must not be reused across captures; outside_host_fence includes submission, scheduling, notification and return handling, not a root cause verdict')
    with args.output.open('x',encoding='utf-8') as f:json.dump(result,f,indent=2)
    print(json.dumps(dict(guest_duration=result['guest_duration'],host_duration=result['host_duration'],
        guest_issues=len(guest['issues']),host_issues=len(host['issues']),joined=len(rows))))


if __name__=='__main__':main()
