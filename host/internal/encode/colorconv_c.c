#include <stdint.h>

static inline uint8_t clamp_u8(int v) {
    if (v < 0) return 0;
    if (v > 255) return 255;
    return (uint8_t)v;
}

// Fast BT.601 limited-range BGRA -> I420 conversion (1:1, no scaling).
// dst_y: w*h, dst_u: (w/2)*(h/2), dst_v: (w/2)*(h/2). w and h MUST be even.
void mr_bgra_to_i420(const uint8_t* bgra, int w, int h,
                     uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v) {
    const int stride = w * 4;
    const int half_w = w >> 1;

    for (int y = 0; y < h; y += 2) {
        const uint8_t* row0 = bgra + (size_t)y * stride;
        const uint8_t* row1 = row0 + stride;
        uint8_t* y0 = dst_y + (size_t)y * w;
        uint8_t* y1 = y0 + w;
        uint8_t* u_row = dst_u + (size_t)(y >> 1) * half_w;
        uint8_t* v_row = dst_v + (size_t)(y >> 1) * half_w;

        for (int x = 0; x < w; x += 2) {
            const int x4 = x * 4;

            int b00 = row0[x4 + 0], g00 = row0[x4 + 1], r00 = row0[x4 + 2];
            int b01 = row0[x4 + 4], g01 = row0[x4 + 5], r01 = row0[x4 + 6];
            int b10 = row1[x4 + 0], g10 = row1[x4 + 1], r10 = row1[x4 + 2];
            int b11 = row1[x4 + 4], g11 = row1[x4 + 5], r11 = row1[x4 + 6];

            y0[x + 0] = (uint8_t)(((66 * r00 + 129 * g00 + 25 * b00 + 128) >> 8) + 16);
            y0[x + 1] = (uint8_t)(((66 * r01 + 129 * g01 + 25 * b01 + 128) >> 8) + 16);
            y1[x + 0] = (uint8_t)(((66 * r10 + 129 * g10 + 25 * b10 + 128) >> 8) + 16);
            y1[x + 1] = (uint8_t)(((66 * r11 + 129 * g11 + 25 * b11 + 128) >> 8) + 16);

            int r = (r00 + r01 + r10 + r11 + 2) >> 2;
            int g = (g00 + g01 + g10 + g11 + 2) >> 2;
            int b = (b00 + b01 + b10 + b11 + 2) >> 2;

            u_row[x >> 1] = clamp_u8(((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128);
            v_row[x >> 1] = clamp_u8(((112 * r - 94 * g - 18 * b + 128) >> 8) + 128);
        }
    }
}

// Fast BGRA -> I420 with fixed-point scaling from (src_w, src_h) to even (dst_w, dst_h).
void mr_bgra_scale_to_i420(const uint8_t* bgra, int src_w, int src_h,
                           int dst_w, int dst_h,
                           uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v) {
    if (src_w == dst_w && src_h == dst_h) {
        mr_bgra_to_i420(bgra, dst_w, dst_h, dst_y, dst_u, dst_v);
        return;
    }

    const int src_stride = src_w * 4;
    const int half_w = dst_w >> 1;
    const uint32_t x_step = (uint32_t)(((uint64_t)src_w << 16) / (uint64_t)dst_w);
    const uint32_t y_step = (uint32_t)(((uint64_t)src_h << 16) / (uint64_t)dst_h);

    for (int dy = 0; dy < dst_h; dy += 2) {
        int sy0 = (int)(((uint64_t)dy * y_step) >> 16);
        int sy1 = (int)(((uint64_t)(dy + 1) * y_step) >> 16);
        if (sy0 >= src_h) sy0 = src_h - 1;
        if (sy1 >= src_h) sy1 = src_h - 1;

        const uint8_t* row0 = bgra + (size_t)sy0 * src_stride;
        const uint8_t* row1 = bgra + (size_t)sy1 * src_stride;
        uint8_t* y0 = dst_y + (size_t)dy * dst_w;
        uint8_t* y1 = y0 + dst_w;
        uint8_t* u_row = dst_u + (size_t)(dy >> 1) * half_w;
        uint8_t* v_row = dst_v + (size_t)(dy >> 1) * half_w;

        uint32_t sx_acc = 0;
        for (int dx = 0; dx < dst_w; dx += 2) {
            int sx0 = (int)(sx_acc >> 16);
            sx_acc += x_step;
            int sx1 = (int)(sx_acc >> 16);
            sx_acc += x_step;
            if (sx0 >= src_w) sx0 = src_w - 1;
            if (sx1 >= src_w) sx1 = src_w - 1;

            const uint8_t* p00 = row0 + sx0 * 4;
            const uint8_t* p01 = row0 + sx1 * 4;
            const uint8_t* p10 = row1 + sx0 * 4;
            const uint8_t* p11 = row1 + sx1 * 4;

            int b00 = p00[0], g00 = p00[1], r00 = p00[2];
            int b01 = p01[0], g01 = p01[1], r01 = p01[2];
            int b10 = p10[0], g10 = p10[1], r10 = p10[2];
            int b11 = p11[0], g11 = p11[1], r11 = p11[2];

            y0[dx + 0] = (uint8_t)(((66 * r00 + 129 * g00 + 25 * b00 + 128) >> 8) + 16);
            y0[dx + 1] = (uint8_t)(((66 * r01 + 129 * g01 + 25 * b01 + 128) >> 8) + 16);
            y1[dx + 0] = (uint8_t)(((66 * r10 + 129 * g10 + 25 * b10 + 128) >> 8) + 16);
            y1[dx + 1] = (uint8_t)(((66 * r11 + 129 * g11 + 25 * b11 + 128) >> 8) + 16);

            int r = (r00 + r01 + r10 + r11 + 2) >> 2;
            int g = (g00 + g01 + g10 + g11 + 2) >> 2;
            int b = (b00 + b01 + b10 + b11 + 2) >> 2;

            u_row[dx >> 1] = clamp_u8(((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128);
            v_row[dx >> 1] = clamp_u8(((112 * r - 94 * g - 18 * b + 128) >> 8) + 128);
        }
    }
}
