#ifndef MR_MF_H264_C_H
#define MR_MF_H264_C_H

#include <stdint.h>

typedef struct mr_mf_enc mr_mf_enc;

mr_mf_enc* mr_mf_h264_open(int w, int h, int fps, int bitrate_bps, char* out_name, int name_cap, int* out_hr);
int        mr_mf_h264_encode_i420(mr_mf_enc* ctx, const uint8_t* i420, int w, int h, int64_t pts_ms,
                                  uint8_t** out_buf, int* out_len, int* out_is_key);
int        mr_mf_h264_force_idr(mr_mf_enc* ctx);
int        mr_mf_h264_set_bitrate(mr_mf_enc* ctx, int bitrate_bps);
void       mr_mf_h264_close(mr_mf_enc* ctx);

#endif
