#define COBJMACROS
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <mfapi.h>
#include <mftransform.h>
#include <mfidl.h>
#include <mferror.h>
#include <codecapi.h>
#include <strmif.h>
#include <stdlib.h>
#include <string.h>
#include "mf_h264_c.h"

// Minimal standard CodecAPI GUIDs in pure C (MinGW codecapi.h uses C++ __uuidof)
static const GUID MR_IID_ICodecAPI                 = {0x901db4c7, 0x31ce, 0x41a2, {0x85,0xdc,0x8f,0xa0,0xbf,0x41,0xb8,0xda}};
static const GUID MR_AVLowLatencyMode              = {0x9c27891a, 0xed7a, 0x40e1, {0x88,0xe8,0xb2,0x27,0x27,0xa0,0x24,0xee}};
static const GUID MR_AVEncCommonRateControlMode    = {0x1c0608e9, 0x370c, 0x4710, {0x8a,0x58,0xcb,0x61,0x81,0xc4,0x24,0x23}};
static const GUID MR_AVEncCommonMeanBitRate        = {0xf7222374, 0x2144, 0x4815, {0xb5,0x50,0xa3,0x7f,0x8e,0x12,0xee,0x52}};
static const GUID MR_AVEncMPVDefaultBPictureCount  = {0x8d390aac, 0xdc5c, 0x4200, {0xb5,0xaf,0x73,0x33,0x4b,0x2c,0x49,0x68}};
static const GUID MR_AVEncH264CABACEnable          = {0xee6cad62, 0xd305, 0x4248, {0xa5,0x0e,0xe1,0xb2,0x55,0xf7,0xca,0xfa}};
static const GUID MR_AVEncVideoForceKeyFrame       = {0x398c1b98, 0x8353, 0x475a, {0x9e,0xf2,0x8f,0x26,0x5d,0x26,0x03,0x45}};

struct mr_mf_enc {
    IMFTransform*          mft;
    IMFMediaEventGenerator* evgen;
    ICodecAPI*             codec;
    int                    is_async;
    int                    w;
    int                    h;
    int                    fps;
    uint32_t               out_buf_size;
    int                    mft_provides_samples;
    uint8_t*               out_buf;
    int                    out_cap;
    int                    need_input_queued;
};

static void set_codec_bool(ICodecAPI* c, const GUID* prop, BOOL val) {
    if (!c) return;
    VARIANT v;
    VariantInit(&v);
    v.vt = VT_BOOL;
    v.boolVal = val ? VARIANT_TRUE : VARIANT_FALSE;
    ICodecAPI_SetValue(c, prop, &v);
}

static void set_codec_ui4(ICodecAPI* c, const GUID* prop, UINT32 val) {
    if (!c) return;
    VARIANT v;
    VariantInit(&v);
    v.vt = VT_UI4;
    v.ulVal = val;
    ICodecAPI_SetValue(c, prop, &v);
}

static void i420_to_nv12(const uint8_t* i420, int w, int h, uint8_t* nv12) {
    size_t ySize = (size_t)w * (size_t)h;
    size_t uvSize = ySize >> 2;
    memcpy(nv12, i420, ySize);
    const uint8_t* u = i420 + ySize;
    const uint8_t* v = u + uvSize;
    uint8_t* uv = nv12 + ySize;
    for (size_t i = 0; i < uvSize; i++) {
        uv[i * 2 + 0] = u[i];
        uv[i * 2 + 1] = v[i];
    }
}

static int has_idr_nal(const uint8_t* data, int len) {
    for (int i = 0; i + 4 < len; i++) {
        if (data[i] == 0 && data[i + 1] == 0) {
            int off = -1;
            if (data[i + 2] == 1) off = i + 3;
            else if (data[i + 2] == 0 && data[i + 3] == 1) off = i + 4;
            if (off >= 0 && off < len) {
                uint8_t nt = data[off] & 0x1F;
                if (nt == 5) return 1;
            }
        }
    }
    return 0;
}

static mr_mf_enc* try_activate_mft(IMFActivate* act, int w, int h, int fps, int bitrate_bps, char* out_name, int name_cap, HRESULT* out_hr) {
    IMFTransform* mft = NULL;
    HRESULT hr = IMFActivate_ActivateObject(act, &IID_IMFTransform, (void**)&mft);
    if (FAILED(hr) || !mft) {
        if (out_hr) *out_hr = hr;
        return NULL;
    }

    int is_async = 0;
    IMFAttributes* attrs = NULL;
    if (SUCCEEDED(IMFTransform_GetAttributes(mft, &attrs)) && attrs) {
        UINT32 asyncFlag = 0;
        if (SUCCEEDED(IMFAttributes_GetUINT32(attrs, &MF_TRANSFORM_ASYNC, &asyncFlag)) && asyncFlag) {
            is_async = 1;
            IMFAttributes_SetUINT32(attrs, &MF_TRANSFORM_ASYNC_UNLOCK, 1);
        }
        IMFAttributes_Release(attrs);
    }

    IMFMediaEventGenerator* evgen = NULL;
    if (is_async) {
        hr = IMFTransform_QueryInterface(mft, &IID_IMFMediaEventGenerator, (void**)&evgen);
        if (FAILED(hr) || !evgen) {
            IMFTransform_Release(mft);
            if (out_hr) *out_hr = hr;
            return NULL;
        }
    }

    ICodecAPI* codec = NULL;
    IMFTransform_QueryInterface(mft, &MR_IID_ICodecAPI, (void**)&codec);
    if (codec) {
        set_codec_bool(codec, &MR_AVLowLatencyMode, TRUE);
        set_codec_ui4(codec, &MR_AVEncCommonRateControlMode, eAVEncCommonRateControlMode_CBR);
        set_codec_ui4(codec, &MR_AVEncCommonMeanBitRate, (UINT32)bitrate_bps);
        set_codec_ui4(codec, &MR_AVEncMPVDefaultBPictureCount, 0);
        set_codec_bool(codec, &MR_AVEncH264CABACEnable, FALSE);
    }

    // Configure Output Type: H.264 Constrained Baseline
    IMFMediaType* outType = NULL;
    hr = MFCreateMediaType(&outType);
    if (FAILED(hr)) goto fail;
    IMFMediaType_SetGUID(outType, &MF_MT_MAJOR_TYPE, &MFMediaType_Video);
    IMFMediaType_SetGUID(outType, &MF_MT_SUBTYPE, &MFVideoFormat_H264);
    IMFMediaType_SetUINT32(outType, &MF_MT_AVG_BITRATE, (UINT32)bitrate_bps);
    IMFMediaType_SetUINT64(outType, &MF_MT_FRAME_SIZE, ((UINT64)(UINT32)w << 32) | (UINT32)h);
    IMFMediaType_SetUINT64(outType, &MF_MT_FRAME_RATE, ((UINT64)(UINT32)fps << 32) | 1);
    IMFMediaType_SetUINT64(outType, &MF_MT_PIXEL_ASPECT_RATIO, ((UINT64)1 << 32) | 1);
    IMFMediaType_SetUINT32(outType, &MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    IMFMediaType_SetUINT32(outType, &MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_Base);

    hr = IMFTransform_SetOutputType(mft, 0, outType, 0);
    IMFMediaType_Release(outType);
    if (FAILED(hr)) goto fail;

    // Configure Input Type: NV12
    IMFMediaType* inType = NULL;
    hr = MFCreateMediaType(&inType);
    if (FAILED(hr)) goto fail;
    IMFMediaType_SetGUID(inType, &MF_MT_MAJOR_TYPE, &MFMediaType_Video);
    IMFMediaType_SetGUID(inType, &MF_MT_SUBTYPE, &MFVideoFormat_NV12);
    IMFMediaType_SetUINT64(inType, &MF_MT_FRAME_SIZE, ((UINT64)(UINT32)w << 32) | (UINT32)h);
    IMFMediaType_SetUINT64(inType, &MF_MT_FRAME_RATE, ((UINT64)(UINT32)fps << 32) | 1);
    IMFMediaType_SetUINT64(inType, &MF_MT_PIXEL_ASPECT_RATIO, ((UINT64)1 << 32) | 1);
    IMFMediaType_SetUINT32(inType, &MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    IMFMediaType_SetUINT32(inType, &MF_MT_DEFAULT_STRIDE, (UINT32)w);

    hr = IMFTransform_SetInputType(mft, 0, inType, 0);
    IMFMediaType_Release(inType);
    if (FAILED(hr)) goto fail;

    MFT_OUTPUT_STREAM_INFO osi;
    memset(&osi, 0, sizeof(osi));
    IMFTransform_GetOutputStreamInfo(mft, 0, &osi);

    hr = IMFTransform_ProcessMessage(mft, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    if (FAILED(hr)) goto fail;
    hr = IMFTransform_ProcessMessage(mft, MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
    if (FAILED(hr)) goto fail;

    if (out_name && name_cap > 1) {
        out_name[0] = '\0';
        WCHAR* wname = NULL;
        UINT32 wlen = 0;
        if (SUCCEEDED(IMFActivate_GetAllocatedString(act, &MFT_FRIENDLY_NAME_Attribute, &wname, &wlen)) && wname) {
            WideCharToMultiByte(CP_UTF8, 0, wname, -1, out_name, name_cap, NULL, NULL);
            CoTaskMemFree(wname);
        }
    }

    mr_mf_enc* ctx = (mr_mf_enc*)calloc(1, sizeof(mr_mf_enc));
    ctx->mft                  = mft;
    ctx->evgen                = evgen;
    ctx->codec                = codec;
    ctx->is_async             = is_async;
    ctx->w                    = w;
    ctx->h                    = h;
    ctx->fps                  = fps;
    ctx->out_buf_size         = osi.cbSize > 0 ? osi.cbSize : (UINT32)(w * h);
    ctx->mft_provides_samples = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) ? 1 : 0;
    ctx->out_cap              = 512 * 1024;
    ctx->out_buf              = (uint8_t*)malloc((size_t)ctx->out_cap);
    return ctx;

fail:
    if (codec) ICodecAPI_Release(codec);
    if (evgen) IMFMediaEventGenerator_Release(evgen);
    IMFTransform_Release(mft);
    if (out_hr) *out_hr = hr;
    return NULL;
}

mr_mf_enc* mr_mf_h264_open(int w, int h, int fps, int bitrate_bps, char* out_name, int name_cap, int* out_hr) {
    CoInitializeEx(NULL, COINIT_MULTITHREADED);
    HRESULT hr = MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
    if (FAILED(hr)) {
        if (out_hr) *out_hr = (int)hr;
        return NULL;
    }

    MFT_REGISTER_TYPE_INFO outInfo;
    outInfo.guidMajorType = MFMediaType_Video;
    outInfo.guidSubtype   = MFVideoFormat_H264;

    IMFActivate** activates = NULL;
    UINT32 count = 0;
    hr = MFTEnumEx(
        MFT_CATEGORY_VIDEO_ENCODER,
        MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER,
        NULL,
        &outInfo,
        &activates,
        &count
    );
    if (FAILED(hr) || count == 0 || !activates) {
        MFShutdown();
        if (out_hr) *out_hr = (int)(FAILED(hr) ? hr : E_FAIL);
        return NULL;
    }

    mr_mf_enc* ctx = NULL;
    HRESULT lastHr = E_FAIL;
    for (UINT32 i = 0; i < count; i++) {
        if (!ctx) {
            ctx = try_activate_mft(activates[i], w, h, fps, bitrate_bps, out_name, name_cap, &lastHr);
        }
        IMFActivate_Release(activates[i]);
    }
    CoTaskMemFree(activates);

    if (!ctx) {
        MFShutdown();
        if (out_hr) *out_hr = (int)lastHr;
        return NULL;
    }
    return ctx;
}

static int drain_output_sample(mr_mf_enc* ctx, uint8_t** out_buf, int* out_len, int* out_is_key) {
    MFT_OUTPUT_DATA_BUFFER odb;
    memset(&odb, 0, sizeof(odb));

    IMFSample* allocSample = NULL;
    if (!ctx->mft_provides_samples) {
        if (FAILED(MFCreateSample(&allocSample))) return -1;
        IMFMediaBuffer* buf = NULL;
        if (FAILED(MFCreateMemoryBuffer(ctx->out_buf_size, &buf))) {
            IMFSample_Release(allocSample);
            return -1;
        }
        IMFSample_AddBuffer(allocSample, buf);
        IMFMediaBuffer_Release(buf);
        odb.pSample = allocSample;
    }

    DWORD status = 0;
    HRESULT hr = IMFTransform_ProcessOutput(ctx->mft, 0, 1, &odb, &status);
    if (odb.pEvents) IMFCollection_Release(odb.pEvents);

    if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
        if (allocSample) IMFSample_Release(allocSample);
        return 0;
    }
    if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
        if (allocSample) IMFSample_Release(allocSample);
        // Re-negotiate output type once
        IMFMediaType* newOut = NULL;
        if (SUCCEEDED(IMFTransform_GetOutputAvailableType(ctx->mft, 0, 0, &newOut)) && newOut) {
            IMFTransform_SetOutputType(ctx->mft, 0, newOut, 0);
            IMFMediaType_Release(newOut);
        }
        return 0;
    }
    if (FAILED(hr) || !odb.pSample) {
        if (allocSample) IMFSample_Release(allocSample);
        return (int)hr;
    }

    IMFMediaBuffer* contiguous = NULL;
    hr = IMFSample_ConvertToContiguousBuffer(odb.pSample, &contiguous);
    if (SUCCEEDED(hr) && contiguous) {
        BYTE* ptr = NULL;
        DWORD curLen = 0;
        if (SUCCEEDED(IMFMediaBuffer_Lock(contiguous, &ptr, NULL, &curLen)) && ptr && curLen > 0) {
            if ((int)curLen > ctx->out_cap) {
                int newCap = (int)curLen + 65536;
                uint8_t* nb = (uint8_t*)realloc(ctx->out_buf, (size_t)newCap);
                if (nb) {
                    ctx->out_buf = nb;
                    ctx->out_cap = newCap;
                }
            }
            if ((int)curLen <= ctx->out_cap) {
                memcpy(ctx->out_buf, ptr, curLen);
                if (out_buf) *out_buf = ctx->out_buf;
                if (out_len) *out_len = (int)curLen;
                if (out_is_key) *out_is_key = has_idr_nal(ctx->out_buf, (int)curLen);
            }
            IMFMediaBuffer_Unlock(contiguous);
        }
        IMFMediaBuffer_Release(contiguous);
    }

    IMFSample_Release(odb.pSample);
    return 0;
}

int mr_mf_h264_encode_i420(mr_mf_enc* ctx, const uint8_t* i420, int w, int h, int64_t pts_ms,
                           uint8_t** out_buf, int* out_len, int* out_is_key) {
    if (!ctx || !ctx->mft || !i420) return -1;
    if (out_len) *out_len = 0;
    if (out_is_key) *out_is_key = 0;

    // Wait for METransformNeedInput if async MFT
    if (ctx->is_async && ctx->evgen && ctx->need_input_queued <= 0) {
        for (int tries = 0; tries < 8; tries++) {
            IMFMediaEvent* ev = NULL;
            HRESULT hr = IMFMediaEventGenerator_GetEvent(ctx->evgen, 0, &ev);
            if (FAILED(hr) || !ev) return (int)hr;
            MediaEventType met = MEUnknown;
            IMFMediaEvent_GetType(ev, &met);
            IMFMediaEvent_Release(ev);
            if (met == METransformNeedInput) {
                ctx->need_input_queued++;
                break;
            } else if (met == METransformHaveOutput) {
                drain_output_sample(ctx, out_buf, out_len, out_is_key);
            }
        }
    }

    DWORD nv12Size = (DWORD)((size_t)w * (size_t)h * 3 / 2);
    IMFSample* sample = NULL;
    IMFMediaBuffer* buf = NULL;
    HRESULT hr = MFCreateSample(&sample);
    if (FAILED(hr)) return (int)hr;
    hr = MFCreateMemoryBuffer(nv12Size, &buf);
    if (FAILED(hr)) { IMFSample_Release(sample); return (int)hr; }

    BYTE* dst = NULL;
    hr = IMFMediaBuffer_Lock(buf, &dst, NULL, NULL);
    if (FAILED(hr)) { IMFMediaBuffer_Release(buf); IMFSample_Release(sample); return (int)hr; }
    i420_to_nv12(i420, w, h, dst);
    IMFMediaBuffer_Unlock(buf);
    IMFMediaBuffer_SetCurrentLength(buf, nv12Size);
    IMFSample_AddBuffer(sample, buf);
    IMFMediaBuffer_Release(buf);

    LONGLONG dur100ns = (LONGLONG)(10000000 / (ctx->fps > 0 ? ctx->fps : 30));
    IMFSample_SetSampleTime(sample, pts_ms * 10000LL);
    IMFSample_SetSampleDuration(sample, dur100ns);

    hr = IMFTransform_ProcessInput(ctx->mft, 0, sample, 0);
    IMFSample_Release(sample);
    if (ctx->is_async && ctx->need_input_queued > 0) {
        ctx->need_input_queued--;
    }
    if (FAILED(hr)) return (int)hr;

    if (ctx->is_async && ctx->evgen) {
        for (int tries = 0; tries < 8; tries++) {
            IMFMediaEvent* ev = NULL;
            hr = IMFMediaEventGenerator_GetEvent(ctx->evgen, 0, &ev);
            if (FAILED(hr) || !ev) return (int)hr;
            MediaEventType met = MEUnknown;
            IMFMediaEvent_GetType(ev, &met);
            IMFMediaEvent_Release(ev);
            if (met == METransformHaveOutput) {
                return drain_output_sample(ctx, out_buf, out_len, out_is_key);
            } else if (met == METransformNeedInput) {
                ctx->need_input_queued++;
                // Low-latency encoder might need 1 more frame on very first call
                return 0;
            }
        }
        return 0;
    }

    return drain_output_sample(ctx, out_buf, out_len, out_is_key);
}

int mr_mf_h264_force_idr(mr_mf_enc* ctx) {
    if (!ctx || !ctx->codec) return -1;
    set_codec_ui4(ctx->codec, &MR_AVEncVideoForceKeyFrame, 1);
    return 0;
}

int mr_mf_h264_set_bitrate(mr_mf_enc* ctx, int bitrate_bps) {
    if (!ctx || !ctx->codec) return -1;
    set_codec_ui4(ctx->codec, &MR_AVEncCommonMeanBitRate, (UINT32)bitrate_bps);
    return 0;
}

void mr_mf_h264_close(mr_mf_enc* ctx) {
    if (!ctx) return;
    if (ctx->mft) {
        IMFTransform_ProcessMessage(ctx->mft, MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
        IMFTransform_ProcessMessage(ctx->mft, MFT_MESSAGE_COMMAND_FLUSH, 0);
    }
    if (ctx->codec) ICodecAPI_Release(ctx->codec);
    if (ctx->evgen) IMFMediaEventGenerator_Release(ctx->evgen);
    if (ctx->mft)   IMFTransform_Release(ctx->mft);
    if (ctx->out_buf) free(ctx->out_buf);
    free(ctx);
    MFShutdown();
}
