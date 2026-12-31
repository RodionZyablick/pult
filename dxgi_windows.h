#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
// Открывает захват монитора с левым верхним углом x, y.
void *pult_dup_open(int x, int y, int w, int h, long *err);
// 1 = новый кадр записан в dst, 0 = изменений нет, -1 = захват нужно открыть заново.
int pult_dup_grab(void *d, uint8_t *dst, int stride);
void pult_dup_close(void *d);
#ifdef __cplusplus
}
#endif
