#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <math.h>
#include <emmintrin.h>

static inline uint8_t clamp_u8(int v) {
    if (v < 0) return 0;
    if (v > 255) return 255;
    return (uint8_t)v;
}

// Fast BT.601 limited-range BGRA -> I420 conversion (1:1, no scaling).
// stride = bytes per source row. dst_y: w*h, dst_u: (w/2)*(h/2), dst_v: (w/2)*(h/2). w and h MUST be even.
void mr_bgra_to_i420(const uint8_t* bgra, int stride, int w, int h,
                     uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v) {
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

// Fallback only (tiny frames / out of memory): nearest-neighbour BGRA -> I420 scaling from (src_w, src_h) to even (dst_w, dst_h).
void mr_bgra_scale_nearest_to_i420(const uint8_t* bgra, int src_w, int src_h,
                           int dst_w, int dst_h,
                           uint8_t* dst_y, uint8_t* dst_u, uint8_t* dst_v) {
    if (src_w == dst_w && src_h == dst_h) {
        mr_bgra_to_i420(bgra, src_w * 4, dst_w, dst_h, dst_y, dst_u, dst_v);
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

// ---------------------------------------------------------------------------------------------
// Filtered scaling. Nearest-neighbour drops whole pixels (1080p -> 720p loses every 3rd one), which
// erases 1px text strokes. Every destination pixel is instead a weighted sum of all source pixels
// it covers: Catmull-Rom up to 2:1 (keeps text crisp), area average beyond that (4K sources).
// ---------------------------------------------------------------------------------------------
#define FILTER_BITS 14

static double catmull_rom(double x) {
    x = fabs(x);
    if (x < 1.0) return 1.5 * x * x * x - 2.5 * x * x + 1.0;
    if (x < 2.0) return -0.5 * x * x * x + 2.5 * x * x - 4.0 * x + 2.0;
    return 0.0;
}

static int filter_taps(int src, int dst, int multiple) {
    double scale = (double)src / dst;
    if (scale < 1.0) scale = 1.0;
    int taps = scale <= 2.0 ? (int)ceil(4.0 * scale) : (int)ceil(scale) + 1;
    return (taps + multiple - 1) / multiple * multiple; // SIMD applies weights in groups
}

// Fills start[dst] and weights[dst * taps] (each row sums to exactly 1 << FILTER_BITS).
// Requires src >= taps. Contributions beyond the borders are folded onto the edge pixel.
static void build_filter(int src, int dst, int taps, int* start, int16_t* weights) {
    const double ratio = (double)src / dst;
    const double scale = ratio > 1.0 ? ratio : 1.0;
    double w[64];
    for (int d = 0; d < dst; d++) {
        const double center = (d + 0.5) * ratio - 0.5;
        const int first = (int)floor(center - taps / 2.0) + 1;
        int s0 = first;
        if (s0 < 0) s0 = 0;
        if (s0 > src - taps) s0 = src - taps;
        double sum = 0.0;
        for (int t = 0; t < taps; t++) w[t] = 0.0;
        for (int t = 0; t < taps; t++) {
            const int si = first + t;
            double v;
            if (scale <= 2.0) {
                v = catmull_rom((si - center) / scale);
            } else {
                const double lo = fmax(center - scale / 2.0, si - 0.5);
                const double hi = fmin(center + scale / 2.0, si + 0.5);
                v = hi > lo ? hi - lo : 0.0;
            }
            int k = (si < 0 ? 0 : si >= src ? src - 1 : si) - s0;
            w[k] += v;
            sum += v;
        }
        int total = 0, best = 0;
        int16_t* out = weights + (size_t)d * taps;
        for (int t = 0; t < taps; t++) {
            out[t] = (int16_t)lrint(w[t] / sum * (1 << FILTER_BITS));
            total += out[t];
            if (out[t] > out[best]) best = t;
        }
        out[best] = (int16_t)(out[best] + (1 << FILTER_BITS) - total);
        start[d] = s0;
    }
}

static inline __m128i weight_pair(const int16_t* w) {
    int32_t v;
    memcpy(&v, w, sizeof(v));
    return _mm_set1_epi32(v);
}

// Vertical pass: weighted sum of taps source rows -> n int16 values scaled by 64.
static void filter_column(const uint8_t* src, int stride, int n, int taps, const int16_t* w, int16_t* out) {
    const __m128i zero = _mm_setzero_si128();
    const __m128i round = _mm_set1_epi32(1 << (FILTER_BITS - 7));
    int x = 0;
    for (; x + 8 <= n; x += 8) {
        __m128i lo = round, hi = round;
        for (int t = 0; t < taps; t += 2) {
            const uint8_t* p = src + (size_t)t * stride + x;
            const __m128i mix = _mm_unpacklo_epi8(_mm_loadl_epi64((const __m128i*)p),
                                                  _mm_loadl_epi64((const __m128i*)(p + stride)));
            const __m128i wp = weight_pair(w + t);
            lo = _mm_add_epi32(lo, _mm_madd_epi16(_mm_unpacklo_epi8(mix, zero), wp));
            hi = _mm_add_epi32(hi, _mm_madd_epi16(_mm_unpackhi_epi8(mix, zero), wp));
        }
        _mm_storeu_si128((__m128i*)(out + x),
                         _mm_packs_epi32(_mm_srai_epi32(lo, FILTER_BITS - 6), _mm_srai_epi32(hi, FILTER_BITS - 6)));
    }
    for (; x < n; x++) {
        int acc = 1 << (FILTER_BITS - 7);
        for (int t = 0; t < taps; t++) acc += src[(size_t)t * stride + x] * w[t];
        out[x] = (int16_t)(acc >> (FILTER_BITS - 6));
    }
}

// Horizontal pass: taps is a multiple of 8.
static void filter_row(const int16_t* row, int dst_w, int taps, const int* start, const int16_t* weights,
                       uint8_t* out) {
    for (int x = 0; x < dst_w; x++) {
        const int16_t* p = row + start[x];
        const int16_t* w = weights + (size_t)x * taps;
        __m128i acc = _mm_madd_epi16(_mm_loadu_si128((const __m128i*)p), _mm_loadu_si128((const __m128i*)w));
        for (int t = 8; t < taps; t += 8) {
            acc = _mm_add_epi32(acc, _mm_madd_epi16(_mm_loadu_si128((const __m128i*)(p + t)),
                                                    _mm_loadu_si128((const __m128i*)(w + t))));
        }
        acc = _mm_add_epi32(acc, _mm_shuffle_epi32(acc, 0x4E));
        acc = _mm_add_epi32(acc, _mm_shuffle_epi32(acc, 0xB1));
        out[x] = clamp_u8((_mm_cvtsi128_si32(acc) + (1 << (FILTER_BITS + 5))) >> (FILTER_BITS + 6));
    }
}

// Scales destination rows [y0, y1) of one 8-bit plane, so callers can split a frame across threads.
// Returns 0 when filtering is not possible (plane too small, out of memory).
int mr_scale_plane(const uint8_t* src, int src_w, int src_h, uint8_t* dst, int dst_w, int dst_h, int y0, int y1) {
    const int tx = filter_taps(src_w, dst_w, 8), ty = filter_taps(src_h, dst_h, 2);
    if (tx > 64 || ty > 64 || src_w < tx || src_h < ty) return 0;
    int* start = (int*)malloc(((size_t)dst_w + dst_h) * sizeof(int));
    int16_t* weights = (int16_t*)malloc(((size_t)dst_w * tx + (size_t)dst_h * ty) * sizeof(int16_t));
    int16_t* row = (int16_t*)malloc((size_t)src_w * sizeof(int16_t));
    const int ok = start && weights && row;
    if (ok) {
        int* start_y = start + dst_w;
        int16_t* weights_y = weights + (size_t)dst_w * tx;
        build_filter(src_w, dst_w, tx, start, weights);
        build_filter(src_h, dst_h, ty, start_y, weights_y);
        for (int y = y0; y < y1; y++) {
            filter_column(src + (size_t)start_y[y] * src_w, src_w, src_w, ty, weights_y + (size_t)y * ty, row);
            filter_row(row, dst_w, tx, start, weights, dst + (size_t)y * dst_w);
        }
    }
    free(start);
    free(weights);
    free(row);
    return ok;
}
