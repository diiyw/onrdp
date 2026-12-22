//go:build cgo

#include "native.h"
#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include <stdatomic.h>

#include <freerdp/freerdp.h>
#include <freerdp/transport_io.h>
#include <winpr/winsock.h>
#ifndef _WIN32
#include <arpa/inet.h>
#endif
#include <freerdp/client.h>
#include <freerdp/client/cmdline.h>
#include <freerdp/client/channels.h>
#include <freerdp/client/cliprdr.h>
#include <freerdp/client/disp.h>
#include <freerdp/client/rdpsnd.h>
#include <freerdp/client/rdpgfx.h>
#include <freerdp/gdi/gdi.h>
#include <freerdp/gdi/gfx.h>
#include <freerdp/input.h>
#include <freerdp/settings.h>
#include <freerdp/event.h>
#include <freerdp/error.h>
#include <winpr/cast.h>
#include <winpr/synch.h>
#include <winpr/sysinfo.h>
#include <winpr/clipboard.h>

extern void goRDPFrame(uintptr_t, void*, int, int, int, int, int, int, int, int, const char*);
extern int goRDPDial(uintptr_t, char*, int);
extern void goRDPAudio(uintptr_t, void*, size_t, uint32_t, uint32_t, uint32_t, uint32_t);
extern void goRDPReady(uintptr_t);
extern int goRDPInput(uintptr_t, onrdp_context*, uint64_t);
extern void goRDPClipboard(uintptr_t, void*, int);

struct onrdp_context {
    rdpContext base; /* FreeRDP owns this extended context. */
    uintptr_t handle;
    atomic_bool cancelled;
    HANDLE input_event;
    CliprdrClientContext* clip;
    CRITICAL_SECTION clip_lock;
    BYTE* text;
    size_t text_length;
    BOOL clip_ready;
    DispClientContext* disp;
    CRITICAL_SECTION disp_lock;
    UINT64 max_area;
    UINT64 next_layout;
    UINT32 sent_width, sent_height;
    BOOL disp_ready;
    pcRdpgfxSurfaceCommand surface;
    atomic_int codec;
    _Atomic(const char*) decoder;
    char error[256];
};

static BOOL begin_paint(rdpContext* base) {
    base->gdi->primary->hdc->hwnd->invalid->null = TRUE;
    base->gdi->primary->hdc->hwnd->ninvalid = 0;
    return TRUE;
}
static void publish(onrdp_context* ctx, int x, int y, int width, int height) {
    rdpGdi* g = ctx->base.gdi;
    if (g && g->primary_buffer)
        goRDPFrame(ctx->handle, g->primary_buffer, g->width, g->height,
                   g->stride, x, y, width, height, atomic_load(&ctx->codec), atomic_load(&ctx->decoder));
}
static BOOL end_paint(rdpContext* base) {
    HGDI_RGN r = base->gdi->primary->hdc->hwnd->invalid;
    if (!r->null)
        publish((onrdp_context*)base, r->x, r->y, r->w, r->h);
    return TRUE;
}
static BOOL resize(rdpContext* base) {
    UINT32 w = freerdp_settings_get_uint32(base->settings, FreeRDP_DesktopWidth);
    UINT32 h = freerdp_settings_get_uint32(base->settings, FreeRDP_DesktopHeight);
    if (!w || !h || w > 8192 || h > 8192 || !gdi_resize(base->gdi, w, h))
        return FALSE;
    publish((onrdp_context*)base, 0, 0, w, h);
    return TRUE;
}

/* Clipboard bytes are UTF-16LE including their terminating NUL. Only text is
 * advertised; file, image and device redirection remain disabled. */
static UINT announce(onrdp_context* ctx) {
    if (!ctx->clip || !ctx->clip_ready) return CHANNEL_RC_OK;
    CLIPRDR_FORMAT format = { .formatId = CF_UNICODETEXT };
    CLIPRDR_FORMAT_LIST list = { 0 };
    list.common.msgType = CB_FORMAT_LIST;
    list.numFormats = ctx->text ? 1 : 0;
    list.formats = &format;
    return ctx->clip->ClientFormatList(ctx->clip, &list);
}
static UINT clip_ready(CliprdrClientContext* clip, const CLIPRDR_MONITOR_READY* ready) {
    (void)ready;
    onrdp_context* ctx = clip->custom;
    CLIPRDR_GENERAL_CAPABILITY_SET general = { 0 };
    general.capabilitySetType = CB_CAPSTYPE_GENERAL;
    general.capabilitySetLength = CB_CAPSTYPE_GENERAL_LEN;
    general.version = CB_CAPS_VERSION_2;
    general.generalFlags = CB_USE_LONG_FORMAT_NAMES;
    CLIPRDR_CAPABILITIES caps = { 0 };
    caps.cCapabilitiesSets = 1;
    caps.capabilitySets = (CLIPRDR_CAPABILITY_SET*)&general;
    UINT status = clip->ClientCapabilities(clip, &caps);
    if (status != CHANNEL_RC_OK) return status;
    EnterCriticalSection(&ctx->clip_lock);
    ctx->clip_ready = TRUE;
    status = announce(ctx);
    LeaveCriticalSection(&ctx->clip_lock);
    return status;
}
static UINT clip_formats(CliprdrClientContext* clip, const CLIPRDR_FORMAT_LIST* list) {
    CLIPRDR_FORMAT_LIST_RESPONSE response = { 0 };
    response.common.msgFlags = CB_RESPONSE_OK;
    UINT status = clip->ClientFormatListResponse(clip, &response);
    if (status != CHANNEL_RC_OK) return status;
    for (UINT32 n = 0; n < list->numFormats; n++) {
        if (list->formats[n].formatId == CF_UNICODETEXT) {
            CLIPRDR_FORMAT_DATA_REQUEST request = { .requestedFormatId = CF_UNICODETEXT };
            return clip->ClientFormatDataRequest(clip, &request);
        }
    }
    return CHANNEL_RC_OK;
}
static UINT clip_request(CliprdrClientContext* clip, const CLIPRDR_FORMAT_DATA_REQUEST* request) {
    onrdp_context* ctx = clip->custom;
    CLIPRDR_FORMAT_DATA_RESPONSE response = { 0 };
    EnterCriticalSection(&ctx->clip_lock);
    if (request->requestedFormatId == CF_UNICODETEXT && ctx->text) {
        response.common.msgFlags = CB_RESPONSE_OK;
        response.common.dataLen = (UINT32)ctx->text_length;
        response.requestedFormatData = ctx->text;
    } else response.common.msgFlags = CB_RESPONSE_FAIL;
    UINT status = clip->ClientFormatDataResponse(clip, &response);
    LeaveCriticalSection(&ctx->clip_lock);
    return status;
}
static UINT clip_response(CliprdrClientContext* clip, const CLIPRDR_FORMAT_DATA_RESPONSE* response) {
    onrdp_context* ctx = clip->custom;
    if ((response->common.msgFlags & CB_RESPONSE_OK) && response->requestedFormatData &&
        response->common.dataLen <= 16 * 1024 * 1024 && !(response->common.dataLen & 1))
        goRDPClipboard(ctx->handle, (void*)response->requestedFormatData, response->common.dataLen);
    return CHANNEL_RC_OK;
}
static UINT clip_capabilities(CliprdrClientContext* clip, const CLIPRDR_CAPABILITIES* caps) {
    (void)clip; (void)caps; return CHANNEL_RC_OK;
}
static UINT clip_list_response(CliprdrClientContext* clip, const CLIPRDR_FORMAT_LIST_RESPONSE* response) {
    (void)clip; (void)response; return CHANNEL_RC_OK;
}

static UINT display_caps(DispClientContext* disp, UINT32 monitors, UINT32 factor_a, UINT32 factor_b) {
    onrdp_context* ctx = disp->custom;
    const UINT64 limit = 8192ULL * 8192;
    /* Saturate before the third multiply: server-provided UINT32 values
     * must not overflow and accidentally disable the size limit. */
    UINT64 area = (UINT64)factor_a * factor_b;
    area = area > limit ? limit : area;
    area *= monitors;
    EnterCriticalSection(&ctx->disp_lock);
    ctx->max_area = area > limit ? limit : area;
    ctx->disp_ready = ctx->max_area >= 200 * 200;
    ctx->sent_width = ctx->sent_height = 0;
    /* Windows can ignore a layout sent immediately after capabilities. */
    ctx->next_layout = GetTickCount64() + 500;
    LeaveCriticalSection(&ctx->disp_lock);
    return CHANNEL_RC_OK;
}

void onrdp_resize(onrdp_context* ctx, int width, int height) {
    if (width < 200 || height < 200 || width > 8192 || height > 8192) return;
    EnterCriticalSection(&ctx->disp_lock);
    UINT64 now = GetTickCount64();
    if (!ctx->disp || !ctx->disp_ready || now < ctx->next_layout) goto done;
    UINT32 w = (UINT32)width & ~1U;
    UINT32 h = (UINT32)height;
    if ((UINT64)w * h > ctx->max_area) {
        /* Find the largest fitting width at the requested aspect ratio.
         * Width must be even; both dimensions must be at least 200. */
        UINT32 low = 0, high = w / 2;
        while (low < high) {
            UINT32 mid = (low + high + 1) / 2;
            UINT32 candidate_h = (UINT32)((UINT64)h * (mid * 2) / w);
            if ((UINT64)(mid * 2) * candidate_h <= ctx->max_area) low = mid;
            else high = mid - 1;
        }
        h = (UINT32)((UINT64)h * (low * 2) / w);
        w = low * 2;
    }
    if (w < 200 || h < 200 || (ctx->sent_width == w && ctx->sent_height == h)) goto done;
    DISPLAY_CONTROL_MONITOR_LAYOUT layout = { 0 };
    layout.Flags = DISPLAY_CONTROL_MONITOR_PRIMARY;
    layout.Width = w;
    layout.Height = h;
    layout.DesktopScaleFactor = 100;
    layout.DeviceScaleFactor = 100;
    UINT result = ctx->disp->SendMonitorLayout(ctx->disp, 1, &layout);
    ctx->next_layout = now + 500;
    if (result == CHANNEL_RC_OK) {
        ctx->sent_width = w;
        ctx->sent_height = h;
    }
done:
    LeaveCriticalSection(&ctx->disp_lock);
}

#ifdef __linux__
// Only the packaged Linux FreeRDP reports the backend of a decoded frame.
extern const char* onrdp_take_decoder(void) __attribute__((weak));
#endif

static UINT track_surface(RdpgfxClientContext* gfx, const RDPGFX_SURFACE_COMMAND* cmd) {
    rdpGdi* gdi = gfx->custom;
    onrdp_context* ctx = (onrdp_context*)gdi->context;
    const char* backend = NULL;
#ifdef __linux__
    if (onrdp_take_decoder) onrdp_take_decoder();
#endif
    UINT rc = ctx->surface(gfx, cmd);
    if (rc != CHANNEL_RC_OK) return rc;
#ifdef __linux__
    if (onrdp_take_decoder) backend = onrdp_take_decoder();
#endif
    atomic_store(&ctx->codec, cmd->codecId);
    atomic_store(&ctx->decoder, backend);
    return rc;
}

static UINT gfx_open(RdpgfxClientContext* gfx, BOOL* advertise, BOOL* frame_acks) {
    (void)frame_acks;
    onrdp_context* ctx = gfx->custom;
    rdpGdi* gdi = ctx->base.gdi;
    /* FreeRDP composites the decoded surfaces into the existing framebuffer
     * and invokes BeginPaint/EndPaint for the dirty regions. */
    if (gdi_graphics_pipeline_init(gdi, gfx)) {
        ctx->surface = gfx->SurfaceCommand;
        gfx->SurfaceCommand = track_surface;
        return CHANNEL_RC_OK;
    }

    /* An unsuccessful init may have allocated codecs before reaching the
     * graphics mutex. Skip capability advertisement and partial teardown. */
    *advertise = FALSE;
    freerdp_client_codecs_free(gfx->codecs);
    gfx->codecs = NULL;
    gfx->custom = NULL;
    if (gdi) gdi->gfx = NULL;
    return ERROR_INTERNAL_ERROR;
}

static void channel_connected(void* context, const ChannelConnectedEventArgs* event) {
    onrdp_context* ctx = context;
    if (!strcmp(event->name, RDPGFX_DVC_CHANNEL_NAME)) {
        RdpgfxClientContext* gfx = event->pInterface;
        gfx->custom = ctx;
        gfx->OnOpen = gfx_open;
        return;
    }
    if (!strcmp(event->name, DISP_DVC_CHANNEL_NAME)) {
        EnterCriticalSection(&ctx->disp_lock);
        ctx->disp = event->pInterface;
        ctx->disp->custom = ctx;
        ctx->disp->DisplayControlCaps = display_caps;
        ctx->disp_ready = FALSE;
        LeaveCriticalSection(&ctx->disp_lock);
        return;
    }
    if (strcmp(event->name, CLIPRDR_SVC_CHANNEL_NAME)) return;
    EnterCriticalSection(&ctx->clip_lock);
    CliprdrClientContext* clip = event->pInterface;
    ctx->clip = clip;
    clip->custom = ctx;
    clip->MonitorReady = clip_ready;
    clip->ServerCapabilities = clip_capabilities;
    clip->ServerFormatList = clip_formats;
    clip->ServerFormatListResponse = clip_list_response;
    clip->ServerFormatDataRequest = clip_request;
    clip->ServerFormatDataResponse = clip_response;
    LeaveCriticalSection(&ctx->clip_lock);
}
static void channel_disconnected(void* context, const ChannelDisconnectedEventArgs* event) {
    onrdp_context* ctx = context;
    if (!strcmp(event->name, RDPGFX_DVC_CHANNEL_NAME)) {
        rdpGdi* gdi = ctx->base.gdi;
        if (gdi && gdi->gfx == event->pInterface)
            gdi_graphics_pipeline_uninit(gdi, event->pInterface);
        return;
    }
    if (!strcmp(event->name, DISP_DVC_CHANNEL_NAME)) {
        EnterCriticalSection(&ctx->disp_lock);
        ctx->disp = NULL;
        ctx->disp_ready = FALSE;
        LeaveCriticalSection(&ctx->disp_lock);
        return;
    }
    if (strcmp(event->name, CLIPRDR_SVC_CHANNEL_NAME)) return;
    EnterCriticalSection(&ctx->clip_lock);
    ctx->clip = NULL;
    ctx->clip_ready = FALSE;
    LeaveCriticalSection(&ctx->clip_lock);
}
static BOOL pre_connect(freerdp* instance) {
    rdpContext* base = instance->context;
    if (atomic_load(&((onrdp_context*)base)->cancelled)) return FALSE;
    if (PubSub_SubscribeChannelConnected(base->pubSub, channel_connected) < 0 ||
        PubSub_SubscribeChannelDisconnected(base->pubSub, channel_disconnected) < 0)
        return FALSE;
    return TRUE;
}
static BOOL load_channels(freerdp* instance) {
    return freerdp_client_load_addins(instance->context->channels, instance->context->settings);
}
static BOOL post_connect(freerdp* instance) {
    if (!gdi_init(instance, PIXEL_FORMAT_RGBA32)) return FALSE;
    rdpContext* base = instance->context;
    base->update->BeginPaint = begin_paint;
    base->update->EndPaint = end_paint;
    base->update->DesktopResize = resize;
    publish((onrdp_context*)base, 0, 0, base->gdi->width, base->gdi->height);
    return TRUE;
}
static void post_disconnect(freerdp* instance) {
    rdpContext* base = instance->context;
    PubSub_UnsubscribeChannelConnected(base->pubSub, channel_connected);
    PubSub_UnsubscribeChannelDisconnected(base->pubSub, channel_disconnected);
    gdi_free(instance);
}

static BOOL use_hardware_decode(int color_depth, int enabled) {
    if (!enabled || color_depth != 32) return FALSE;

    /* Linux packages may load a different FreeRDP build at runtime. */
    const char* config = freerdp_get_build_config();
    return strstr(config, " WITH_GFX_H264=ON ") &&
           (strstr(config, " WITH_APPLE_VIDEOTOOLBOX=ON ") ||
            strstr(config, " WITH_FFMPEG_HWACCEL=ON "));
}

int onrdp_loopback_socket(int port, int* peer_port) {
    SOCKET fd = _socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if (fd == INVALID_SOCKET) return -1;
    struct sockaddr_in addr = { 0 };
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    addr.sin_port = htons((uint16_t)port);
    int size = sizeof(addr);
    if (fd > INT_MAX || _connect(fd, (struct sockaddr*)&addr, size) != 0 ||
        _getsockname(fd, (struct sockaddr*)&addr, &size) != 0) {
        closesocket(fd);
        return -1;
    }
    *peer_port = ntohs(addr.sin_port);
    return (int)fd;
}

void onrdp_close_socket(int fd) { closesocket((SOCKET)fd); }

static int dial_forwarded(rdpContext* base, rdpSettings* settings, const char* host, int port, DWORD timeout) {
    return goRDPDial(((onrdp_context*)base)->handle, (char*)host, port);
}

onrdp_context* onrdp_new(uintptr_t handle, const char* host, int port,
    const char* user, const char* password, const char* domain,
    int width, int height, int clipboard, int console, int color_depth, int reduced_effects,
    int hardware_decode, int forwarded, int playback) {
    freerdp* instance = freerdp_new();
    if (!instance) return NULL;
    instance->ContextSize = sizeof(onrdp_context);
    if (!freerdp_context_new(instance)) { freerdp_free(instance); return NULL; }
    onrdp_context* ctx = (onrdp_context*)instance->context;
    ctx->handle = handle;
    atomic_init(&ctx->cancelled, FALSE);
    atomic_init(&ctx->codec, -1);
    atomic_init(&ctx->decoder, NULL);
    InitializeCriticalSection(&ctx->clip_lock);
    InitializeCriticalSection(&ctx->disp_lock);
    ctx->input_event = CreateEvent(NULL, TRUE, FALSE, NULL);
    if (!ctx->input_event) goto fail;
    instance->PreConnect = pre_connect;
    instance->LoadChannels = load_channels;
    instance->PostConnect = post_connect;
    instance->PostDisconnect = post_disconnect;
    rdpSettings* s = ctx->base.settings;
    const BOOL gfx = use_hardware_decode(color_depth, hardware_decode);
#define SET(kind, name, value) if (!freerdp_settings_set_##kind(s, FreeRDP_##name, value)) goto fail
    if (forwarded) {
        const rdpTransportIo* defaults = freerdp_get_io_callbacks(&ctx->base);
        if (!defaults) goto fail;
        rdpTransportIo io = *defaults;
        io.TCPConnect = dial_forwarded;
        if (!freerdp_set_io_callbacks(&ctx->base, &io)) goto fail;
        SET(uint32, ProxyType, PROXY_TYPE_IGNORE);
        /* An SSH direct-tcpip channel cannot carry a separate RDP UDP transport. */
        SET(bool, SupportMultitransport, FALSE);
    }
    SET(string, ServerHostname, host);
    SET(uint32, ServerPort, port);
    SET(string, Username, user);
    SET(string, Password, password);
    SET(string, Domain, domain);
    SET(uint32, DesktopWidth, width);
    SET(uint32, DesktopHeight, height);
    SET(uint32, ColorDepth, color_depth);
    SET(bool, CompressionEnabled, TRUE);
    SET(uint32, PerformanceFlags, reduced_effects ?
        PERF_DISABLE_WALLPAPER | PERF_DISABLE_FULLWINDOWDRAG |
        PERF_DISABLE_MENUANIMATIONS | PERF_DISABLE_CURSOR_SHADOW : PERF_FLAG_NONE);
    SET(bool, DisableWallpaper, reduced_effects);
    SET(bool, DisableFullWindowDrag, reduced_effects);
    SET(bool, DisableMenuAnims, reduced_effects);
    SET(bool, DisableCursorShadow, reduced_effects);
    SET(bool, AllowFontSmoothing, color_depth == 32);
    SET(uint32, TcpConnectTimeout, 10000);
    SET(bool, IgnoreCertificate, TRUE); /* Same certificate policy as the former backend. */
    SET(bool, SupportGraphicsPipeline, gfx);
    if (gfx) {
        SET(bool, GfxH264, TRUE);
        SET(bool, GfxAVC444, TRUE);
        SET(bool, GfxAVC444v2, TRUE);
        SET(bool, FastPathOutput, TRUE);
        SET(bool, FrameMarkerCommandEnabled, TRUE);
        /* FreeRDP reads this flag when requesting hardware decoding. The
         * framebuffer is still backed by gdi_init and delivered to Onix. */
        SET(bool, SoftwareGdi, FALSE);
    }
    SET(bool, SupportDisplayControl, TRUE);
    SET(bool, DynamicResolutionUpdate, TRUE);
    SET(bool, RedirectClipboard, clipboard);
    SET(bool, ConsoleSession, console);
    SET(bool, AudioPlayback, playback);
    SET(bool, RemoteConsoleAudio, FALSE);
    if (playback) {
        const char* const args[] = { RDPSND_CHANNEL_NAME, "sys:onrdp" };
        if (!freerdp_client_add_static_channel(s, ARRAYSIZE(args), args) ||
            !freerdp_client_add_dynamic_channel(s, ARRAYSIZE(args), args)) goto fail;
    }
    SET(bool, AudioCapture, FALSE);
    SET(bool, RedirectDrives, FALSE);
    SET(bool, RedirectPrinters, FALSE);
    SET(bool, RedirectSmartCards, FALSE);
    SET(bool, RedirectSerialPorts, FALSE);
    SET(bool, RedirectParallelPorts, FALSE);
#undef SET
    return ctx;
fail:
    onrdp_free(ctx);
    return NULL;
}
int onrdp_run(onrdp_context* ctx) {
    freerdp* instance = ctx->base.instance;
    if (freerdp_connect(instance)) {
        goRDPReady(ctx->handle);
        while (!freerdp_shall_disconnect_context(&ctx->base)) {
            /* Reset before draining input so an enqueue during the drain keeps
             * the wait signalled. Input never waits for the next 16 ms poll. */
            ResetEvent(ctx->input_event);
            UINT64 received = 0;
            if (!freerdp_get_stats(ctx->base.rdp, &received, NULL, NULL, NULL)) received = 0;
            if (!goRDPInput(ctx->handle, ctx, received)) break;
            HANDLE events[MAXIMUM_WAIT_OBJECTS];
            DWORD n = freerdp_get_event_handles(&ctx->base, events, MAXIMUM_WAIT_OBJECTS - 1);
            if (!n || n >= MAXIMUM_WAIT_OBJECTS) break;
            events[n++] = ctx->input_event;
            if (WaitForMultipleObjects(n, events, FALSE, 16) == WAIT_FAILED ||
                !freerdp_check_event_handles(&ctx->base)) break;
        }
    }
    UINT32 code = freerdp_get_last_error(&ctx->base);
    UINT32 info = freerdp_error_info(instance);
    snprintf(ctx->error, sizeof(ctx->error), "%s (0x%08x)",
        info ? freerdp_get_error_info_string(info) : (code ? freerdp_get_last_error_string(code) : "Remote session disconnected"),
        info ? info : code);
    freerdp_disconnect(instance);
    /* Deliberate logoff, session takeover and authentication failures must
     * remain visible instead of reconnecting and stealing the session back. */
    return (!info || info == ERRINFO_PEER_DISCONNECTED) &&
        (code == FREERDP_ERROR_SUCCESS || code == FREERDP_ERROR_CONNECT_TRANSPORT_FAILED ||
         code == FREERDP_ERROR_CONNECT_FAILED || code == FREERDP_ERROR_DNS_NAME_NOT_FOUND);
}
void onrdp_wake(onrdp_context* ctx) {
    SetEvent(ctx->input_event);
}
void onrdp_abort(onrdp_context* ctx) {
    atomic_store(&ctx->cancelled, TRUE);
    freerdp_abort_connect_context(&ctx->base);
}
const char* onrdp_error(onrdp_context* ctx) { return ctx->error; }
void onrdp_free(onrdp_context* ctx) {
    if (!ctx) return;
    freerdp* instance = ctx->base.instance;
    free(ctx->text);
    if (ctx->input_event) CloseHandle(ctx->input_event);
    DeleteCriticalSection(&ctx->clip_lock);
    DeleteCriticalSection(&ctx->disp_lock);
    freerdp_context_free(instance);
    freerdp_free(instance);
}
int onrdp_input(onrdp_context* ctx, int kind, uint16_t flags, uint16_t code, int x, int y) {
    rdpInput* input = ctx->base.input;
    switch (kind) {
        case 1: return freerdp_input_send_keyboard_event(input, flags, (UINT8)code);
        case 2: return freerdp_input_send_unicode_keyboard_event(input, flags, code);
        case 3: return freerdp_input_send_mouse_event(input, flags, x, y);
        default: return FALSE;
    }
}
int onrdp_clipboard(onrdp_context* ctx, const uint8_t* text, size_t length) {
    if (length > 16 * 1024 * 1024) return FALSE;
    BYTE* copy = calloc(1, length + 2);
    if (!copy) return FALSE;
    if (length) memcpy(copy, text, length);
    EnterCriticalSection(&ctx->clip_lock);
    free(ctx->text);
    ctx->text = copy;
    ctx->text_length = length + 2;
    UINT status = announce(ctx);
    LeaveCriticalSection(&ctx->clip_lock);
    return status == CHANNEL_RC_OK;
}

/* Supply an RDPSND device for both channel variants. This keeps the output
 * per session, including when the session belongs to a relay viewer. */
typedef struct {
    rdpsndDevicePlugin base;
    uintptr_t handle;
    UINT32 rate, channels, bits, volume;
} onrdp_sound;

static BOOL sound_supported(rdpsndDevicePlugin* dev, const AUDIO_FORMAT* f) {
    return f->wFormatTag == WAVE_FORMAT_PCM &&
           (f->wBitsPerSample == 8 || f->wBitsPerSample == 16 ||
            f->wBitsPerSample == 24 || f->wBitsPerSample == 32) &&
           (f->nChannels == 1 || f->nChannels == 2);
}

static BOOL sound_open(rdpsndDevicePlugin* dev, const AUDIO_FORMAT* f, UINT32 latency) {
    onrdp_sound* sound = (onrdp_sound*)dev;
    sound->rate = f->nSamplesPerSec;
    sound->channels = f->nChannels;
    sound->bits = f->wBitsPerSample;
    return TRUE;
}

static UINT32 sound_volume(rdpsndDevicePlugin* dev) {
    return ((onrdp_sound*)dev)->volume;
}

static BOOL sound_set_volume(rdpsndDevicePlugin* dev, UINT32 volume) {
    ((onrdp_sound*)dev)->volume = volume;
    return TRUE;
}

static UINT sound_play(rdpsndDevicePlugin* dev, const BYTE* data, size_t size) {
    onrdp_sound* sound = (onrdp_sound*)dev;
    goRDPAudio(sound->handle, (void*)data, size, sound->rate, sound->channels, sound->bits, sound->volume);
    return 40; /* Device and mixer buffering in milliseconds. */
}

static void sound_free(rdpsndDevicePlugin* dev) {
    free(dev);
}

static UINT VCAPITYPE sound_entry(PFREERDP_RDPSND_DEVICE_ENTRY_POINTS entry) {
    onrdp_context* ctx = (onrdp_context*)freerdp_rdpsnd_get_context(entry->rdpsnd);
    if (!ctx) return CHANNEL_RC_INITIALIZATION_ERROR;
    onrdp_sound* sound = calloc(1, sizeof(*sound));
    if (!sound) return CHANNEL_RC_NO_MEMORY;
    sound->handle = ctx->handle;
    sound->volume = UINT32_MAX;
    sound->base.FormatSupported = sound_supported;
    sound->base.Open = sound_open;
    sound->base.GetVolume = sound_volume;
    sound->base.SetVolume = sound_set_volume;
    sound->base.Play = sound_play;
    sound->base.Free = sound_free;
    entry->pRegisterRdpsndDevice(entry->rdpsnd, &sound->base);
    return CHANNEL_RC_OK;
}

static PVIRTUALCHANNELENTRY load_addin(LPCSTR name, LPCSTR subsystem, LPCSTR type, DWORD flags) {
    if (name && subsystem && !strcmp(name, RDPSND_CHANNEL_NAME) && !strcmp(subsystem, "onrdp"))
        return WINPR_FUNC_PTR_CAST(&sound_entry, PVIRTUALCHANNELENTRY);
    return freerdp_channels_load_static_addin_entry(name, subsystem, type, flags);
}

void onrdp_init(void) {
    freerdp_register_addin_provider(load_addin, 0);
}
