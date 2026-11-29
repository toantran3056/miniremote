#ifndef MR_CAPTURE_C_H
#define MR_CAPTURE_C_H

#include <stdint.h>

#define MR_CAP_OK          0
#define MR_CAP_NO_CHANGE   1
#define MR_CAP_ACCESS_LOST 2
#define MR_CAP_ERR        -1

typedef struct mr_dxgi_ctx mr_dxgi_ctx;

mr_dxgi_ctx* mr_dxgi_init(int* out_w, int* out_h);
int          mr_dxgi_grab(mr_dxgi_ctx* ctx, uint8_t* dst_bgra, int dst_size, int timeout_ms);
void         mr_dxgi_close(mr_dxgi_ctx* ctx);

int          mr_gdi_size(int* out_w, int* out_h);
int          mr_gdi_grab(uint8_t* dst_bgra, int w, int h);

// Draws the current Windows cursor onto a top-down BGRA buffer (w x h).
// Returns 1 if cursor is visible and drawn, 0 otherwise.
// Also fills out_x, out_y, out_sig so Go can detect cursor movement on idle frames.
int          mr_cursor_state(int* out_x, int* out_y, uint64_t* out_sig);
int          mr_draw_cursor_bgra(uint8_t* bgra, int w, int h);

#endif
