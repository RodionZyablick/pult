#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
void *pult_enc_new(int w, int h, int fps, int bitrate, int threads);
void pult_enc_rate(void *e, int fps, int bitrate);
// Кодирует кадр BGRX, уменьшая его в n раз. 0 = успех, данные живут до следующего вызова.
int pult_enc_frame(void *e, const uint8_t *bgrx, int stride, int n, int idr, int64_t ms, uint8_t **out, int *len, int *key);
void pult_enc_free(void *e);
#ifdef __cplusplus
}
#endif
