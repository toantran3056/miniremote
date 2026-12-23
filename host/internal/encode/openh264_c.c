#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdlib.h>
#include <string.h>
#include "codec_api.h"
#include "openh264_c.h"

typedef int  (__cdecl *PFN_WelsCreateSVCEncoder)(ISVCEncoder** ppEncoder);
typedef void (__cdecl *PFN_WelsDestroySVCEncoder)(ISVCEncoder* pEncoder);

struct mr_h264_enc {
    HMODULE                 mod;
    PFN_WelsDestroySVCEncoder destroy_fn;
    ISVCEncoder*            enc;
    int                     w;
    int                     h;
    int                     bitrate;
    uint8_t*                out_buf;
    int                     out_cap;
};

mr_h264_enc* mr_h264_open(const char* dll_path, int w, int h, int fps, int bitrate_bps, int threads, int screen_mode, int* out_err) {
    if (out_err) *out_err = 0;
    HMODULE mod = LoadLibraryA(dll_path);
    if (!mod) {
        if (out_err) *out_err = -1;
        return NULL;
    }

    PFN_WelsCreateSVCEncoder create_fn = (PFN_WelsCreateSVCEncoder)GetProcAddress(mod, "WelsCreateSVCEncoder");
    PFN_WelsDestroySVCEncoder destroy_fn = (PFN_WelsDestroySVCEncoder)GetProcAddress(mod, "WelsDestroySVCEncoder");
    if (!create_fn || !destroy_fn) {
        FreeLibrary(mod);
        if (out_err) *out_err = -2;
        return NULL;
    }

    ISVCEncoder* enc = NULL;
    if (create_fn(&enc) != 0 || !enc) {
        FreeLibrary(mod);
        if (out_err) *out_err = -3;
        return NULL;
    }

    int traceLevel = WELS_LOG_QUIET;
    (*enc)->SetOption(enc, ENCODER_OPTION_TRACE_LEVEL, &traceLevel);

    SEncParamExt param;
    memset(&param, 0, sizeof(param));
    (*enc)->GetDefaultParams(enc, &param);

    int num_slices = threads > 1 ? threads : 1;
    if (num_slices > 4) num_slices = 4;

    param.iUsageType                 = screen_mode ? SCREEN_CONTENT_REAL_TIME : CAMERA_VIDEO_REAL_TIME;
    param.iPicWidth                  = w;
    param.iPicHeight                 = h;
    param.iTargetBitrate             = bitrate_bps;
    param.iMaxBitrate                = (int)(bitrate_bps * 1.25);
    param.iRCMode                    = RC_BITRATE_MODE;
    param.iMinQp                     = 20;
    param.iMaxQp                     = 40;
    param.fMaxFrameRate              = (float)fps;
    param.iSpatialLayerNum           = 1;
    param.iTemporalLayerNum          = 1;
    param.iComplexityMode            = LOW_COMPLEXITY;
    param.uiIntraPeriod              = 0; // IDR on start + PLI/FIR
    param.eSpsPpsIdStrategy          = CONSTANT_ID;
    param.iEntropyCodingModeFlag     = 0; // CAVLC (Constrained Baseline)
    param.bEnableFrameSkip           = false; // skipping dropped ~1 in 4 frames while scrolling text
    param.bEnableDenoise             = false;
    param.bEnableBackgroundDetection = false;
    param.bEnableSceneChangeDetect   = false;
    param.bEnableAdaptiveQuant       = false;
    param.iMultipleThreadIdc         = (unsigned short)num_slices;

    param.sSpatialLayers[0].iVideoWidth        = w;
    param.sSpatialLayers[0].iVideoHeight       = h;
    param.sSpatialLayers[0].fFrameRate         = (float)fps;
    param.sSpatialLayers[0].iSpatialBitrate    = bitrate_bps;
    param.sSpatialLayers[0].iMaxSpatialBitrate = (int)(bitrate_bps * 1.2);
    param.sSpatialLayers[0].uiProfileIdc       = PRO_BASELINE;
    param.sSpatialLayers[0].uiLevelIdc         = LEVEL_UNKNOWN;
    if (num_slices > 1) {
        param.sSpatialLayers[0].sSliceArgument.uiSliceMode = SM_FIXEDSLCNUM_SLICE;
        param.sSpatialLayers[0].sSliceArgument.uiSliceNum  = (unsigned int)num_slices;
    } else {
        param.sSpatialLayers[0].sSliceArgument.uiSliceMode = SM_SINGLE_SLICE;
    }

    int rc = (*enc)->InitializeExt(enc, &param);
    if (rc != cmResultSuccess) {
        destroy_fn(enc);
        FreeLibrary(mod);
        if (out_err) *out_err = rc;
        return NULL;
    }

    int videoFormat = videoFormatI420;
    (*enc)->SetOption(enc, ENCODER_OPTION_DATAFORMAT, &videoFormat);

    mr_h264_enc* ctx = (mr_h264_enc*)calloc(1, sizeof(mr_h264_enc));
    ctx->mod        = mod;
    ctx->destroy_fn = destroy_fn;
    ctx->enc        = enc;
    ctx->w          = w;
    ctx->h          = h;
    ctx->bitrate    = bitrate_bps;
    ctx->out_cap    = 512 * 1024;
    ctx->out_buf    = (uint8_t*)malloc((size_t)ctx->out_cap);
    return ctx;
}

int mr_h264_encode(mr_h264_enc* ctx, const uint8_t* i420, int w, int h, int64_t pts_ms,
                   uint8_t** out_buf, int* out_len, int* out_is_key) {
    if (!ctx || !ctx->enc || !i420) return -1;
    if (out_len) *out_len = 0;
    if (out_is_key) *out_is_key = 0;

    SSourcePicture pic;
    memset(&pic, 0, sizeof(pic));
    pic.iPicWidth    = w;
    pic.iPicHeight   = h;
    pic.iColorFormat = videoFormatI420;
    pic.uiTimeStamp  = pts_ms;
    pic.iStride[0]   = w;
    pic.iStride[1]   = w >> 1;
    pic.iStride[2]   = w >> 1;
    pic.pData[0]     = (unsigned char*)i420;
    pic.pData[1]     = (unsigned char*)(i420 + (size_t)w * h);
    pic.pData[2]     = (unsigned char*)(i420 + (size_t)w * h + ((size_t)w * h >> 2));

    SFrameBSInfo info;
    memset(&info, 0, sizeof(info));

    int rc = (*ctx->enc)->EncodeFrame(ctx->enc, &pic, &info);
    if (rc != cmResultSuccess) {
        return rc;
    }
    if (info.eFrameType == videoFrameTypeSkip || info.eFrameType == videoFrameTypeInvalid) {
        return 0;
    }

    int total = 0;
    for (int i = 0; i < info.iLayerNum; i++) {
        SLayerBSInfo* layer = &info.sLayerInfo[i];
        int layerSize = 0;
        for (int j = 0; j < layer->iNalCount; j++) {
            layerSize += layer->pNalLengthInByte[j];
        }
        total += layerSize;
    }

    if (total > ctx->out_cap) {
        int newCap = total + 65536;
        uint8_t* nb = (uint8_t*)realloc(ctx->out_buf, (size_t)newCap);
        if (!nb) return -4;
        ctx->out_buf = nb;
        ctx->out_cap = newCap;
    }

    int off = 0;
    for (int i = 0; i < info.iLayerNum; i++) {
        SLayerBSInfo* layer = &info.sLayerInfo[i];
        int layerSize = 0;
        for (int j = 0; j < layer->iNalCount; j++) {
            layerSize += layer->pNalLengthInByte[j];
        }
        if (layerSize > 0 && layer->pBsBuf) {
            memcpy(ctx->out_buf + off, layer->pBsBuf, (size_t)layerSize);
            off += layerSize;
        }
    }

    if (out_buf) *out_buf = ctx->out_buf;
    if (out_len) *out_len = off;
    if (out_is_key) {
        *out_is_key = (info.eFrameType == videoFrameTypeIDR || info.eFrameType == videoFrameTypeI) ? 1 : 0;
    }
    return 0;
}

int mr_h264_force_idr(mr_h264_enc* ctx) {
    if (!ctx || !ctx->enc) return -1;
    return (*ctx->enc)->ForceIntraFrame(ctx->enc, true);
}

int mr_h264_set_bitrate(mr_h264_enc* ctx, int bitrate_bps) {
    if (!ctx || !ctx->enc) return -1;
    // OpenH264 rejects a target above the current maximum (and a maximum below the target), so the
    // two are changed in the order that keeps max >= target throughout.
    SBitrateInfo target, maxi;
    target.iLayer = maxi.iLayer = SPATIAL_LAYER_0;
    target.iBitrate = bitrate_bps;
    maxi.iBitrate   = (int)(bitrate_bps * 1.2);
    int raising = bitrate_bps > ctx->bitrate;
    int rc = (*ctx->enc)->SetOption(ctx->enc, raising ? ENCODER_OPTION_MAX_BITRATE : ENCODER_OPTION_BITRATE, raising ? &maxi : &target);
    if (rc != 0) return rc;
    rc = (*ctx->enc)->SetOption(ctx->enc, raising ? ENCODER_OPTION_BITRATE : ENCODER_OPTION_MAX_BITRATE, raising ? &target : &maxi);
    if (rc == 0) ctx->bitrate = bitrate_bps;
    return rc;
}

void mr_h264_close(mr_h264_enc* ctx) {
    if (!ctx) return;
    if (ctx->enc) {
        (*ctx->enc)->Uninitialize(ctx->enc);
        if (ctx->destroy_fn) ctx->destroy_fn(ctx->enc);
        ctx->enc = NULL;
    }
    if (ctx->mod) {
        FreeLibrary(ctx->mod);
        ctx->mod = NULL;
    }
    if (ctx->out_buf) {
        free(ctx->out_buf);
        ctx->out_buf = NULL;
    }
    free(ctx);
}
