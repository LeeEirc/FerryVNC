// SPDX-License-Identifier: LGPL-2.1-or-later
// Built into the bundled libavcodec. Keep struct access and the callback
// in the same compilation as FFmpeg, independent of the Go process ABI.
#include "avcodec.h"
#include "libavutil/hwcontext.h"

static const AVCodecHWConfig *ferry_config(const AVCodec *codec,
                                          enum AVHWDeviceType type)
{
    const AVCodecHWConfig *cfg;
    for (int i = 0; (cfg = avcodec_get_hw_config(codec, i)); ++i) {
        if (cfg->device_type == type &&
            (cfg->methods & AV_CODEC_HW_CONFIG_METHOD_HW_DEVICE_CTX))
            return cfg;
    }
    return NULL;
}

static enum AVPixelFormat ferry_get_format(AVCodecContext *ctx,
                                           const enum AVPixelFormat *formats)
{
    const AVCodecHWConfig *cfg;
    const AVHWDeviceContext *device;

    if (!ctx->hw_device_ctx)
        return AV_PIX_FMT_NONE;
    device = (const AVHWDeviceContext *)ctx->hw_device_ctx->data;
    cfg = ferry_config(ctx->codec, device->type);
    if (!cfg)
        return AV_PIX_FMT_NONE;

    // FFmpeg may retry without the GPU format after a driver rejects
    // this stream. Let the caller replay from a clean software context.
    for (; *formats != AV_PIX_FMT_NONE; ++formats)
        if (*formats == cfg->pix_fmt)
            return *formats;
    return AV_PIX_FMT_NONE;
}

int avcodec_ferry_hw_setup(AVCodecContext *ctx, const AVCodec *codec,
                           AVBufferRef *device_ref);

int avcodec_ferry_hw_setup(AVCodecContext *ctx, const AVCodec *codec,
                           AVBufferRef *device_ref)
{
    const AVHWDeviceContext *device;
    const AVCodecHWConfig *cfg;

    if (!ctx || !codec || ctx->codec != codec || !device_ref ||
        ctx->hw_device_ctx || avcodec_is_open(ctx))
        return AVERROR(EINVAL);
    device = (const AVHWDeviceContext *)device_ref->data;
    cfg = ferry_config(codec, device->type);
    if (!cfg)
        return AVERROR(ENOSYS);
    ctx->hw_device_ctx = av_buffer_ref(device_ref);
    if (!ctx->hw_device_ctx)
        return AVERROR(ENOMEM);
    ctx->get_format = ferry_get_format;
    return cfg->pix_fmt;
}
