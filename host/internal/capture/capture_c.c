#define COBJMACROS
#define INITGUID
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <initguid.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <stdlib.h>
#include <string.h>
#include "capture_c.h"

struct mr_dxgi_ctx {
    ID3D11Device*           device;
    ID3D11DeviceContext*    context;
    IDXGIOutputDuplication* dupl;
    ID3D11Texture2D*        staging;
    int                     width;
    int                     height;
};

static void mr_dxgi_release_all(mr_dxgi_ctx* c) {
    if (!c) return;
    if (c->staging) { ID3D11Texture2D_Release(c->staging); c->staging = NULL; }
    if (c->dupl)    { IDXGIOutputDuplication_Release(c->dupl); c->dupl = NULL; }
    if (c->context) { ID3D11DeviceContext_Release(c->context); c->context = NULL; }
    if (c->device)  { ID3D11Device_Release(c->device); c->device = NULL; }
}

mr_dxgi_ctx* mr_dxgi_init(int* out_w, int* out_h) {
    mr_dxgi_ctx* c = (mr_dxgi_ctx*)calloc(1, sizeof(mr_dxgi_ctx));
    if (!c) return NULL;

    D3D_FEATURE_LEVEL fl;
    HRESULT hr = D3D11CreateDevice(
        NULL,
        D3D_DRIVER_TYPE_HARDWARE,
        NULL,
        0,
        NULL, 0,
        D3D11_SDK_VERSION,
        &c->device,
        &fl,
        &c->context
    );
    if (FAILED(hr)) {
        free(c);
        return NULL;
    }

    IDXGIDevice* dxgiDev = NULL;
    IDXGIAdapter* adapter = NULL;
    IDXGIOutput* output = NULL;
    IDXGIOutput1* output1 = NULL;

    hr = ID3D11Device_QueryInterface(c->device, &IID_IDXGIDevice, (void**)&dxgiDev);
    if (FAILED(hr)) goto fail;

    hr = IDXGIDevice_GetParent(dxgiDev, &IID_IDXGIAdapter, (void**)&adapter);
    if (FAILED(hr)) goto fail;

    hr = IDXGIAdapter_EnumOutputs(adapter, 0, &output);
    if (FAILED(hr)) goto fail;

    hr = IDXGIOutput_QueryInterface(output, &IID_IDXGIOutput1, (void**)&output1);
    if (FAILED(hr)) goto fail;

    hr = IDXGIOutput1_DuplicateOutput(output1, (IUnknown*)c->device, &c->dupl);
    if (FAILED(hr)) goto fail;

    DXGI_OUTDUPL_DESC duplDesc;
    IDXGIOutputDuplication_GetDesc(c->dupl, &duplDesc);
    c->width  = (int)duplDesc.ModeDesc.Width;
    c->height = (int)duplDesc.ModeDesc.Height;

    D3D11_TEXTURE2D_DESC td;
    memset(&td, 0, sizeof(td));
    td.Width              = (UINT)c->width;
    td.Height             = (UINT)c->height;
    td.MipLevels          = 1;
    td.ArraySize          = 1;
    td.Format             = DXGI_FORMAT_B8G8R8A8_UNORM;
    td.SampleDesc.Count   = 1;
    td.Usage              = D3D11_USAGE_STAGING;
    td.CPUAccessFlags     = D3D11_CPU_ACCESS_READ;

    hr = ID3D11Device_CreateTexture2D(c->device, &td, NULL, &c->staging);
    if (FAILED(hr)) goto fail;

    if (out_w) *out_w = c->width;
    if (out_h) *out_h = c->height;

    IDXGIOutput1_Release(output1);
    IDXGIOutput_Release(output);
    IDXGIAdapter_Release(adapter);
    IDXGIDevice_Release(dxgiDev);
    return c;

fail:
    if (output1) IDXGIOutput1_Release(output1);
    if (output)  IDXGIOutput_Release(output);
    if (adapter) IDXGIAdapter_Release(adapter);
    if (dxgiDev) IDXGIDevice_Release(dxgiDev);
    mr_dxgi_release_all(c);
    free(c);
    return NULL;
}

int mr_dxgi_grab(mr_dxgi_ctx* ctx, uint8_t* dst_bgra, int dst_size, int timeout_ms) {
    if (!ctx || !ctx->dupl || !dst_bgra) return MR_CAP_ERR;
    int expected = ctx->width * ctx->height * 4;
    if (dst_size < expected) return MR_CAP_ERR;

    DXGI_OUTDUPL_FRAME_INFO info;
    IDXGIResource* res = NULL;
    HRESULT hr = IDXGIOutputDuplication_AcquireNextFrame(ctx->dupl, (UINT)timeout_ms, &info, &res);
    if (hr == DXGI_ERROR_WAIT_TIMEOUT) {
        return MR_CAP_NO_CHANGE;
    }
    if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_INVALID_CALL) {
        return MR_CAP_ACCESS_LOST;
    }
    if (FAILED(hr)) {
        return MR_CAP_ERR;
    }

    // If LastPresentTime == 0, desktop pixels did not change (e.g. cursor-only event).
    if (info.LastPresentTime.QuadPart == 0) {
        if (res) IDXGIResource_Release(res);
        IDXGIOutputDuplication_ReleaseFrame(ctx->dupl);
        return MR_CAP_NO_CHANGE;
    }

    ID3D11Texture2D* tex = NULL;
    hr = IDXGIResource_QueryInterface(res, &IID_ID3D11Texture2D, (void**)&tex);
    IDXGIResource_Release(res);
    if (FAILED(hr) || !tex) {
        IDXGIOutputDuplication_ReleaseFrame(ctx->dupl);
        return MR_CAP_ERR;
    }

    ID3D11DeviceContext_CopyResource(ctx->context, (ID3D11Resource*)ctx->staging, (ID3D11Resource*)tex);
    ID3D11Texture2D_Release(tex);
    IDXGIOutputDuplication_ReleaseFrame(ctx->dupl);

    D3D11_MAPPED_SUBRESOURCE mapped;
    hr = ID3D11DeviceContext_Map(ctx->context, (ID3D11Resource*)ctx->staging, 0, D3D11_MAP_READ, 0, &mapped);
    if (FAILED(hr)) {
        return MR_CAP_ERR;
    }

    int rowBytes = ctx->width * 4;
    const uint8_t* src = (const uint8_t*)mapped.pData;
    uint8_t* dst = dst_bgra;
    if ((int)mapped.RowPitch == rowBytes) {
        memcpy(dst, src, (size_t)rowBytes * (size_t)ctx->height);
    } else {
        for (int y = 0; y < ctx->height; y++) {
            memcpy(dst + (size_t)y * rowBytes, src + (size_t)y * mapped.RowPitch, (size_t)rowBytes);
        }
    }

    ID3D11DeviceContext_Unmap(ctx->context, (ID3D11Resource*)ctx->staging, 0);
    return MR_CAP_OK;
}

void mr_dxgi_close(mr_dxgi_ctx* ctx) {
    if (!ctx) return;
    mr_dxgi_release_all(ctx);
    free(ctx);
}

int mr_gdi_size(int* out_w, int* out_h) {
    int w = GetSystemMetrics(SM_CXSCREEN);
    int h = GetSystemMetrics(SM_CYSCREEN);
    if (w <= 0 || h <= 0) return MR_CAP_ERR;
    if (out_w) *out_w = w;
    if (out_h) *out_h = h;
    return MR_CAP_OK;
}

int mr_gdi_grab(uint8_t* dst_bgra, int w, int h) {
    if (!dst_bgra || w <= 0 || h <= 0) return MR_CAP_ERR;

    HDC hScreen = GetDC(NULL);
    if (!hScreen) return MR_CAP_ERR;
    HDC hMem = CreateCompatibleDC(hScreen);
    if (!hMem) { ReleaseDC(NULL, hScreen); return MR_CAP_ERR; }

    BITMAPINFO bmi;
    memset(&bmi, 0, sizeof(bmi));
    bmi.bmiHeader.biSize        = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth       = w;
    bmi.bmiHeader.biHeight      = -h; // top-down
    bmi.bmiHeader.biPlanes      = 1;
    bmi.bmiHeader.biBitCount    = 32;
    bmi.bmiHeader.biCompression = BI_RGB;

    void* bits = NULL;
    HBITMAP hBmp = CreateDIBSection(hMem, &bmi, DIB_RGB_COLORS, &bits, NULL, 0);
    if (!hBmp || !bits) {
        DeleteDC(hMem);
        ReleaseDC(NULL, hScreen);
        return MR_CAP_ERR;
    }

    HGDIOBJ old = SelectObject(hMem, hBmp);
    BOOL ok = BitBlt(hMem, 0, 0, w, h, hScreen, 0, 0, SRCCOPY);
    if (ok) {
        memcpy(dst_bgra, bits, (size_t)w * (size_t)h * 4);
    }

    SelectObject(hMem, old);
    DeleteObject(hBmp);
    DeleteDC(hMem);
    ReleaseDC(NULL, hScreen);
    return ok ? MR_CAP_OK : MR_CAP_ERR;
}

int mr_cursor_state(int* out_x, int* out_y, uint64_t* out_sig) {
    CURSORINFO ci;
    ci.cbSize = sizeof(CURSORINFO);
    if (!GetCursorInfo(&ci) || !(ci.flags & CURSOR_SHOWING)) {
        if (out_x) *out_x = -1;
        if (out_y) *out_y = -1;
        if (out_sig) *out_sig = 0;
        return 0;
    }
    if (out_x) *out_x = (int)ci.ptScreenPos.x;
    if (out_y) *out_y = (int)ci.ptScreenPos.y;
    if (out_sig) *out_sig = (uint64_t)(uintptr_t)ci.hCursor;
    return 1;
}

int mr_draw_cursor_bgra(uint8_t* bgra, int w, int h) {
    CURSORINFO ci;
    ci.cbSize = sizeof(CURSORINFO);
    if (!GetCursorInfo(&ci) || !(ci.flags & CURSOR_SHOWING) || !ci.hCursor) {
        return 0;
    }

    ICONINFO ii;
    int hotX = 0, hotY = 0;
    if (GetIconInfo(ci.hCursor, &ii)) {
        hotX = (int)ii.xHotspot;
        hotY = (int)ii.yHotspot;
        if (ii.hbmColor) DeleteObject(ii.hbmColor);
        if (ii.hbmMask)  DeleteObject(ii.hbmMask);
    }

    int cx = (int)ci.ptScreenPos.x - hotX;
    int cy = (int)ci.ptScreenPos.y - hotY;
    const int box = 48; // cursor patch size

    int x0 = cx < 0 ? 0 : cx;
    int y0 = cy < 0 ? 0 : cy;
    int x1 = cx + box > w ? w : cx + box;
    int y1 = cy + box > h ? h : cy + box;
    int pw = x1 - x0;
    int ph = y1 - y0;
    if (pw <= 0 || ph <= 0) return 0;

    HDC hScreen = GetDC(NULL);
    HDC hMem = CreateCompatibleDC(hScreen);
    BITMAPINFO bmi;
    memset(&bmi, 0, sizeof(bmi));
    bmi.bmiHeader.biSize        = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth       = pw;
    bmi.bmiHeader.biHeight      = -ph;
    bmi.bmiHeader.biPlanes      = 1;
    bmi.bmiHeader.biBitCount    = 32;
    bmi.bmiHeader.biCompression = BI_RGB;

    void* bits = NULL;
    HBITMAP hBmp = CreateDIBSection(hMem, &bmi, DIB_RGB_COLORS, &bits, NULL, 0);
    if (!hBmp || !bits) {
        DeleteDC(hMem);
        ReleaseDC(NULL, hScreen);
        return 0;
    }

    // Copy background patch from bgra into DIB
    uint8_t* dstPatch = (uint8_t*)bits;
    for (int y = 0; y < ph; y++) {
        memcpy(dstPatch + (size_t)y * pw * 4,
               bgra + ((size_t)(y0 + y) * w + x0) * 4,
               (size_t)pw * 4);
    }

    HGDIOBJ old = SelectObject(hMem, hBmp);
    DrawIconEx(hMem, cx - x0, cy - y0, ci.hCursor, 0, 0, 0, NULL, DI_NORMAL);
    GdiFlush();

    // Copy composited patch back into bgra
    for (int y = 0; y < ph; y++) {
        memcpy(bgra + ((size_t)(y0 + y) * w + x0) * 4,
               dstPatch + (size_t)y * pw * 4,
               (size_t)pw * 4);
    }

    SelectObject(hMem, old);
    DeleteObject(hBmp);
    DeleteDC(hMem);
    ReleaseDC(NULL, hScreen);
    return 1;
}
