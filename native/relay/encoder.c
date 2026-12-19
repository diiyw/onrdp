// One low-delay H.264 encoder per active Linux relay desktop.
// A missing device, unsupported profile or delayed packet returns control
// to the tile writer. No software video encoder is selected implicitly.
#include <stdint.h>
#include <stdlib.h>
#include <libavcodec/avcodec.h>
#include <libavutil/hwcontext.h>
#include <libavutil/opt.h>
#include <libswscale/swscale.h>

struct encoder {
    AVCodecContext *codec;
    AVFrame *nv12, *surface;
    AVPacket *packet;
    struct SwsContext *convert;
    int64_t pts;
};

void onrdp_encoder_close(struct encoder *e) {
    if (!e) return;
    av_packet_free(&e->packet);
    av_frame_free(&e->nv12);
    av_frame_free(&e->surface);
    avcodec_free_context(&e->codec);
    sws_freeContext(e->convert);
    free(e);
}

struct encoder *onrdp_encoder_open(int w, int h) {
    const AVCodec *codec = avcodec_find_encoder_by_name("h264_vaapi");
    if (!codec || w < 64 || h < 64 || (w | h) & 1 || w > 8192 || h > 8192) return NULL;
    struct encoder *e = calloc(1, sizeof(*e));
    if (!e) return NULL;
    AVCodecContext *c = e->codec = avcodec_alloc_context3(codec);
    if (!c) goto fail;
    if (av_hwdevice_ctx_create(&c->hw_device_ctx, AV_HWDEVICE_TYPE_VAAPI,
                               getenv("ONRDP_VAAPI_DEVICE"), NULL, 0) < 0) goto fail;
    c->hw_frames_ctx = av_hwframe_ctx_alloc(c->hw_device_ctx);
    if (!c->hw_frames_ctx) goto fail;
    AVHWFramesContext *pool = (AVHWFramesContext *)c->hw_frames_ctx->data;
    pool->format = c->pix_fmt = AV_PIX_FMT_VAAPI;
    pool->sw_format = AV_PIX_FMT_NV12;
    pool->width = c->width = w;
    pool->height = c->height = h;
    pool->initial_pool_size = 6;
    if (av_hwframe_ctx_init(c->hw_frames_ctx) < 0) goto fail;
    c->time_base = (AVRational){1, 30};
    c->framerate = (AVRational){30, 1};
    c->gop_size = 60;
    c->max_b_frames = 0;
    c->flags |= AV_CODEC_FLAG_LOW_DELAY;
    c->bit_rate = av_clip(w*h*2, 1000000, 12000000);
    av_opt_set_int(c->priv_data, "async_depth", 1, 0);
    if (avcodec_open2(c, codec, NULL) < 0) goto fail;
    e->convert = sws_getContext(w, h, AV_PIX_FMT_RGBA, w, h, AV_PIX_FMT_NV12,
                                SWS_FAST_BILINEAR, NULL, NULL, NULL);
    e->packet = av_packet_alloc();
    e->surface = av_frame_alloc();
    e->nv12 = av_frame_alloc();
    if (!e->convert || !e->packet || !e->surface || !e->nv12) goto fail;
    e->nv12->width = w;
    e->nv12->height = h;
    e->nv12->format = AV_PIX_FMT_NV12;
    if (av_frame_get_buffer(e->nv12, 32) < 0) goto fail;
    return e;
fail:
    onrdp_encoder_close(e);
    return NULL;
}

// A packet is borrowed until the next call. With no B frames, each input
// must yield an access unit even when the desktop immediately goes idle.
int onrdp_encoder_frame(struct encoder *e, const uint8_t *pixels, const uint8_t **data) {
    AVCodecContext *c = e->codec;
    const uint8_t *src[4] = {pixels};
    const int strides[4] = {4*c->width};
    av_packet_unref(e->packet);
    av_frame_unref(e->surface);
    if (sws_scale(e->convert, src, strides, 0, c->height, e->nv12->data,
                  e->nv12->linesize) != c->height ||
        av_hwframe_get_buffer(c->hw_frames_ctx, e->surface, 0) < 0 ||
        av_hwframe_transfer_data(e->surface, e->nv12, 0) < 0) return -1;
    e->surface->pts = e->pts++;
    if (avcodec_send_frame(c, e->surface) < 0 ||
        avcodec_receive_packet(c, e->packet) < 0 ||
        (e->pts == 1 && !(e->packet->flags & AV_PKT_FLAG_KEY))) return -1;
    *data = e->packet->data;
    return e->packet->size;
}
