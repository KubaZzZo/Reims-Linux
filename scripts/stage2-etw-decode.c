//go:build ignore

/* x64 MinGW. Read rundown from trace start even for bounded exports. */
#include <wchar.h>
#include <windows.h>
#include <evntrace.h>
#include <evntcons.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>

_Static_assert(sizeof(EVENT_RECORD) == 112 && offsetof(EVENT_RECORD, UserData) == 96,
               "unexpected x64 EVENT_RECORD ABI");
_Static_assert(sizeof(EVENT_TRACE_LOGFILEW) == 448 &&
               offsetof(EVENT_TRACE_LOGFILEW, EventRecordCallback) == 424,
               "unexpected x64 EVENT_TRACE_LOGFILEW ABI");
static const GUID thread = {0x3d6fa8d1,0xfe05,0x11d0,{0x9d,0xda,0x00,0xc0,0x4f,0xd7,0xba,0x7c}};
static const GUID process = {0x3d6fa8d0,0xfe05,0x11d0,{0x9d,0xda,0x00,0xc0,0x4f,0xd7,0xba,0x7c}};
static const GUID dxg = {0x802ec45a,0x1e99,0x4b83,{0x99,0x20,0x87,0xc9,0x82,0x77,0xba,0x9d}};
static const GUID dwm = {0x9e9bba3c,0x2e38,0x40cb,{0x99,0xf4,0x9e,0x82,0x81,0x42,0x51,0x64}};
static ULONG pid, filter;
static LONGLONG lower, upper, first, last;
static int bounded, failed;
static unsigned char *owned;
static size_t capacity;

static ULONG word(const BYTE *p) {
    ULONG v;
    memcpy(&v, p, sizeof v);
    return v;
}
static int active(ULONG tid) { return tid < capacity && owned[tid]; }
static void life(ULONG owner, ULONG tid, unsigned op, LONGLONG t) {
    if (!tid || (filter && tid != filter)) return;
    if (active(tid)) {
        printf("E,%lld,%lu\n", t, tid);
        owned[tid] = 0;
    }
    if (owner != pid || (op != 1 && op != 3)) return;
    if (tid >= capacity) {
        size_t n = (size_t)tid + 4096;
        if (n > 1u << 26) { failed = 1; return; }
        void *buf = realloc(owned, n);
        if (!buf) { failed = 1; return; }
        owned = buf;
        memset(owned + capacity, 0, n - capacity);
        capacity = n;
    }
    owned[tid] = 1;
    printf("T,%lld,%lu\n", t, tid);
}
static void WINAPI receive(PEVENT_RECORD e) {
    const EVENT_HEADER *h = &e->EventHeader;
    LONGLONG t = h->TimeStamp.QuadPart;
    if (failed || bounded || t <= 0) return;
    if (upper && t > upper) { bounded = 1; return; }
    if (!first) first = t;
    last = t;
    const EVENT_DESCRIPTOR d = h->EventDescriptor;
    unsigned op = d.Opcode, n = e->UserDataLength;
    const BYTE *p = e->UserData;
    if (IsEqualGUID(&h->ProviderId, &thread)) {
        if (op >= 1 && op <= 4) {
            if (d.Version != 3 || n < 8) { failed = 1; return; }
            /* Thread v3 payload carries ProcessId then ThreadId. */
            life(word(p), word(p+4), op, t);
        } else if (t >= lower && op == 36) {
            if (d.Version != 5 || n < 28) { failed = 1; return; }
            ULONG next = word(p), old = word(p+4);
            if (active(old)) printf("O,%lld,%lu,%u,%u\n", t, old, p[14], p[12]);
            if (active(next)) printf("I,%lld,%lu\n", t, next);
        } else if (t >= lower && op == 50) {
            if (d.Version != 2 || n < 8) { failed = 1; return; }
            if (active(word(p))) printf("R,%lld,%lu\n", t, word(p));
        }
    } else if (IsEqualGUID(&h->ProviderId, &process) && op >= 1 && op <= 4) {
        /* Process v3/v4 UniqueProcessKey precedes ProcessId. */
        unsigned off = (h->Flags & EVENT_HEADER_FLAG_32_BIT_HEADER) ? 4 : 8;
        if (d.Version < 3 || d.Version > 4 || n < off+4) { failed = 1; return; }
        if (word(p+off) == pid) printf("L,%lld,%u\n", t, op);
    } else if (t >= lower && h->ProcessId == pid && (!filter || h->ThreadId == filter) &&
               IsEqualGUID(&h->ProviderId, &dxg) && d.Id == 184) {
        if (d.Version != 1 || op != 0 || n != 44 || !active(h->ThreadId)) {
            printf("U,%lld,%lu\n", t, h->ThreadId);
            return;
        }
        uint64_t window;
        memcpy(&window, p+4, sizeof window);
        printf("P,%lld,%lu,%lu,%llu,%lu\n", t, h->ThreadId, word(p),
               (unsigned long long)window, word(p+24));
    } else if (t >= lower && IsEqualGUID(&h->ProviderId, &dwm) &&
               d.Id == 15 && d.Version == 0 && op == 1) {
        printf("D,%lld,%lu,%lu\n", t, h->ThreadId, h->ProcessId);
    }
}
static ULONG WINAPI more(PEVENT_TRACE_LOGFILEW log) {
    (void)log;
    return !bounded && !failed && !ferror(stdout);
}
static LONGLONG number(const wchar_t *s) {
    wchar_t *end;
    LONGLONG v = _wcstoi64(s, &end, 10);
    if (!*s || *end || v < 0) exit(2);
    return v;
}
int wmain(int argc, wchar_t **argv) {
    if (argc != 6) return 2;
    pid = number(argv[2]); filter = number(argv[3]);
    lower = number(argv[4]); upper = number(argv[5]);
    if (!pid || (upper && lower >= upper)) return 2;
    EVENT_TRACE_LOGFILEW log = {0};
    log.LogFileName = argv[1];
    log.ProcessTraceMode = PROCESS_TRACE_MODE_EVENT_RECORD | PROCESS_TRACE_MODE_RAW_TIMESTAMP;
    log.EventRecordCallback = receive;
    log.BufferCallback = more;
    TRACEHANDLE handle = OpenTraceW(&log);
    if (handle == INVALID_PROCESSTRACE_HANDLE) {
        fprintf(stderr, "OpenTraceW failed %lu\n", GetLastError());
        return 3;
    }
    TRACE_LOGFILE_HEADER *hdr = &log.LogfileHeader;
    printf("H,%lld,%lld,%lld,%lld,%lu,%lu,%lu\n", hdr->PerfFreq.QuadPart,
           hdr->BootTime.QuadPart, hdr->StartTime.QuadPart, hdr->EndTime.QuadPart,
           hdr->ReservedFlags, hdr->EventsLost, hdr->BuffersLost);
    ULONG status = ProcessTrace(&handle, 1, NULL, NULL);
    CloseTrace(handle);
    free(owned);
    if (failed || (status && !(bounded && status == ERROR_CANCELLED))) {
        fprintf(stderr, "ProcessTrace=%lu invalid_lifecycle_or_schema=%d\n", status, failed);
        return 4;
    }
    printf("Z,%lld,%lld,%lu,%d\n", first, last, log.EventsLost, bounded);
    return fflush(stdout) || ferror(stdout) ? 5 : 0;
}
