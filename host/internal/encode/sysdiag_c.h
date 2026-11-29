#ifndef MR_SYSDIAG_C_H
#define MR_SYSDIAG_C_H

// Fills out_buf with newline-separated DXGI GPU adapter names. Returns count.
int mr_enum_gpus(char* out_buf, int buf_size);

// Fills out_buf with newline-separated Media Foundation hardware H.264 encoder names. Returns count.
int mr_enum_mf_h264_hw_encoders(char* out_buf, int buf_size);

#endif
