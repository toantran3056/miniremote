#ifndef MR_OPENH264_C_H
#define MR_OPENH264_C_H

#include <stdint.h>

typedef struct mr_h264_enc mr_h264_enc;

mr_h264_enc* mr_h264_open(const char* dll_path, int w, int h, int fps, int bitrate_bps, int threads, int screen_mode, int* out_err);
int          mr_h264_encode(mr_h264_enc* ctx, const uint8_t* i420, int w, int h, int64_t pts_ms,
                            uint8_t** out_buf, int* out_len, int* out_is_key);
int          mr_h264_force_idr(mr_h264_enc* ctx);
int          mr_h264_set_bitrate(mr_h264_enc* ctx, int bitrate_bps);
void         mr_h264_close(mr_h264_enc* ctx);

#endif
