#!/usr/bin/env python3
"""Compile the exact patched selector with D3D11 API doubles, on Linux/WSL."""
import argparse
import hashlib
import json
import pathlib
import subprocess
import tempfile

PREFIX = r'''
#include <assert.h>
#include <stdbool.h>
#include <stdio.h>
typedef unsigned int UINT;
typedef int HRESULT;
typedef unsigned long GUID;
typedef struct { unsigned ConfigBitstreamRaw; GUID guidConfigBitstreamEncryption; } D3D11_VIDEO_DECODER_CONFIG;
typedef struct { int unused; } D3D11_VIDEO_DECODER_DESC;
struct virgl_video_codec { int profile; };
static struct { void *video_device; } g_vid;
static const GUID DXVA_NoEncrypt=0;
static D3D11_VIDEO_DECODER_CONFIG configs[4];
static int config_count, count_status, failed_index, chosen_index;
#define FAILED(x) ((x)<0)
#define IsEqualGUID(a,b) (*(a)==*(b))
#define virgl_error(...) ((void)0)
#define virgl_warn(...) ((void)0)
static bool vid_diag_enabled(void) { return false; }
static bool is_supported_h264_profile(int p) { return p==1; }
static HRESULT ID3D11VideoDevice_GetVideoDecoderConfigCount(void *v, const D3D11_VIDEO_DECODER_DESC *d, UINT *n) {
 (void)v; (void)d; *n=config_count; return count_status;
}
static HRESULT ID3D11VideoDevice_GetVideoDecoderConfig(void *v, const D3D11_VIDEO_DECODER_DESC *d, UINT i, D3D11_VIDEO_DECODER_CONFIG *out) {
 (void)v; (void)d; chosen_index=i; if((int)i==failed_index) return -1; *out=configs[i]; return 0;
}
'''
SUFFIX = r'''
static void reset(void) {
 config_count=2; count_status=0; failed_index=-1; chosen_index=-1;
 configs[0]=(D3D11_VIDEO_DECODER_CONFIG){1,0};
 configs[1]=(D3D11_VIDEO_DECODER_CONFIG){2,0};
}
int main(void) {
 struct virgl_video_codec h264={1}, hevc={2}; D3D11_VIDEO_DECODER_DESC d={0}; D3D11_VIDEO_DECODER_CONFIG out;
 reset(); assert(pick_decoder_config(&h264,&d,&out)==0 && chosen_index==1 && out.ConfigBitstreamRaw==2);
 reset(); configs[0].ConfigBitstreamRaw=2; assert(pick_decoder_config(&h264,&d,&out)==0 && chosen_index==0);
 reset(); configs[0]=(D3D11_VIDEO_DECODER_CONFIG){2,1}; assert(pick_decoder_config(&h264,&d,&out)==0 && chosen_index==1);
 reset(); configs[1].guidConfigBitstreamEncryption=1; assert(pick_decoder_config(&h264,&d,&out)==-1);
 reset(); configs[1].ConfigBitstreamRaw=1; assert(pick_decoder_config(&h264,&d,&out)==-1);
 reset(); configs[0].ConfigBitstreamRaw=2; failed_index=0; assert(pick_decoder_config(&h264,&d,&out)==0 && chosen_index==1);
 reset(); count_status=-1; assert(pick_decoder_config(&h264,&d,&out)==-1 && chosen_index==-1);
 reset(); config_count=0; assert(pick_decoder_config(&h264,&d,&out)==-1 && chosen_index==-1);
 reset(); assert(pick_decoder_config(&hevc,&d,&out)==0 && chosen_index==0 && out.ConfigBitstreamRaw==1);
 reset(); failed_index=0; assert(pick_decoder_config(&hevc,&d,&out)==-1);
 puts("10 actual H.264/HEVC selector cases passed"); return 0;
}
'''

def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--source',type=pathlib.Path,required=True)
    p.add_argument('--cc',default='cc')
    p.add_argument('--mutation-check',action='store_true')
    p.add_argument('--temp-root',type=pathlib.Path,required=True)
    args=p.parse_args()
    base=pathlib.Path(__file__).resolve().parent
    manifest=json.loads((base/'manifest.json').read_text())
    assert hashlib.sha256((base/'h264-short-config.patch').read_bytes()).hexdigest()==manifest['patch_sha256']
    raw=args.source.read_bytes()
    assert hashlib.sha256(raw).hexdigest()==manifest['after_sha256'], 'source differs from reviewed patch'
    text=raw.decode()
    start=text.index('static int pick_decoder_config(')
    end=text.index('\nstruct virgl_video_codec *virgl_video_create_codec',start)
    function=text[start:end]
    args.temp_root.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(dir=args.temp_root,prefix='h264-selector-') as tmp:
        root=pathlib.Path(tmp)
        source=root/'selector.c';exe=root/'selector'
        def build(code):
            source.write_text(PREFIX+code+SUFFIX)
            subprocess.run([args.cc,'-std=c17','-Wall','-Wextra','-Werror','-fsanitize=address,undefined',str(source),'-o',str(exe)],check=True)
        build(function)
        subprocess.run([str(exe)],check=True)
        if args.mutation_check:
            mutant=function.replace('is_supported_h264_profile(codec->profile)','(is_supported_h264_profile(codec->profile) && 0)')
            assert mutant!=function
            build(mutant)
            result=subprocess.run([str(exe)],capture_output=True)
            assert result.returncode!=0,'tests accepted old first-config behavior'
            print('Regression rejected first-config mutation')

if __name__=='__main__':main()
