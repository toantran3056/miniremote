#define COBJMACROS
#define INITGUID
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <initguid.h>
#include <dxgi.h>
#include <mfapi.h>
#include <mftransform.h>
#include <mfidl.h>
#include <stdio.h>
#include <string.h>
#include "sysdiag_c.h"

static void append_line_utf8(char* out_buf, int buf_size, int* pos, const WCHAR* wstr) {
    if (!wstr || *pos >= buf_size - 2) return;
    int avail = buf_size - *pos - 2;
    int n = WideCharToMultiByte(CP_UTF8, 0, wstr, -1, out_buf + *pos, avail, NULL, NULL);
    if (n > 1) {
        *pos += (n - 1);
        out_buf[(*pos)++] = '\n';
        out_buf[*pos] = '\0';
    }
}

int mr_enum_gpus(char* out_buf, int buf_size) {
    if (!out_buf || buf_size < 4) return 0;
    out_buf[0] = '\0';
    int pos = 0;
    int count = 0;

    IDXGIFactory* factory = NULL;
    if (FAILED(CreateDXGIFactory(&IID_IDXGIFactory, (void**)&factory)) || !factory) {
        return 0;
    }
    for (UINT i = 0; i < 8; i++) {
        IDXGIAdapter* adapter = NULL;
        if (IDXGIFactory_EnumAdapters(factory, i, &adapter) == DXGI_ERROR_NOT_FOUND) {
            break;
        }
        if (adapter) {
            DXGI_ADAPTER_DESC desc;
            if (SUCCEEDED(IDXGIAdapter_GetDesc(adapter, &desc))) {
                append_line_utf8(out_buf, buf_size, &pos, desc.Description);
                count++;
            }
            IDXGIAdapter_Release(adapter);
        }
    }
    IDXGIFactory_Release(factory);
    return count;
}

int mr_enum_mf_h264_hw_encoders(char* out_buf, int buf_size) {
    if (!out_buf || buf_size < 4) return 0;
    out_buf[0] = '\0';
    int pos = 0;

    HRESULT hrInit = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    if (FAILED(MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET))) {
        if (SUCCEEDED(hrInit)) CoUninitialize();
        return 0;
    }

    MFT_REGISTER_TYPE_INFO outType;
    outType.guidMajorType = MFMediaType_Video;
    outType.guidSubtype   = MFVideoFormat_H264;

    IMFActivate** activates = NULL;
    UINT32 count = 0;
    HRESULT hr = MFTEnumEx(
        MFT_CATEGORY_VIDEO_ENCODER,
        MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER,
        NULL,
        &outType,
        &activates,
        &count
    );

    int found = 0;
    if (SUCCEEDED(hr) && activates) {
        for (UINT32 i = 0; i < count; i++) {
            WCHAR* name = NULL;
            UINT32 nameLen = 0;
            if (SUCCEEDED(IMFActivate_GetAllocatedString(activates[i], &MFT_FRIENDLY_NAME_Attribute, &name, &nameLen)) && name) {
                append_line_utf8(out_buf, buf_size, &pos, name);
                CoTaskMemFree(name);
                found++;
            }
            IMFActivate_Release(activates[i]);
        }
        CoTaskMemFree(activates);
    }

    MFShutdown();
    if (SUCCEEDED(hrInit)) CoUninitialize();
    return found;
}
