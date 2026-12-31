//go:build h264

#include "h264.h"
#include "codec_api.h"
#include <cstring>
#include <vector>

struct Enc {
  ISVCEncoder *e = nullptr;
  int w, h;
  std::vector<uint8_t> yuv, out;
};

void *pult_enc_new(int w, int h, int fps, int bitrate, int threads) {
  Enc *c = new Enc;
  c->w = w; c->h = h;
  c->yuv.resize(w * h * 3 / 2);
  if (WelsCreateSVCEncoder(&c->e) || !c->e) { delete c; return nullptr; }
  int lv = WELS_LOG_QUIET;
  c->e->SetOption(ENCODER_OPTION_TRACE_LEVEL, &lv);
  SEncParamExt p;
  c->e->GetDefaultParams(&p);
  p.iUsageType = SCREEN_CONTENT_REAL_TIME;
  p.iPicWidth = w; p.iPicHeight = h;
  p.fMaxFrameRate = fps;
  p.iTargetBitrate = bitrate;
  p.iMaxBitrate = UNSPECIFIED_BIT_RATE;
  p.iRCMode = RC_BITRATE_MODE;
  p.bEnableFrameSkip = true; // иначе кодек не удержит скорость
  p.iMinQp = 12; p.iMaxQp = 40;
  p.uiIntraPeriod = 0; // ключевые кадры только по запросу
  p.iNumRefFrame = 1;
  p.iMultipleThreadIdc = threads;
  p.iComplexityMode = LOW_COMPLEXITY;
  p.bEnableSceneChangeDetect = true;
  p.bEnableBackgroundDetection = false;
  p.bEnableAdaptiveQuant = false;
  p.bEnableLongTermReference = false;
  p.eSpsPpsIdStrategy = CONSTANT_ID;
  p.iSpatialLayerNum = 1;
  SSpatialLayerConfig &l = p.sSpatialLayers[0];
  l.iVideoWidth = w; l.iVideoHeight = h;
  l.fFrameRate = fps;
  l.iSpatialBitrate = bitrate;
  l.iMaxSpatialBitrate = UNSPECIFIED_BIT_RATE;
  l.uiProfileIdc = PRO_BASELINE;
  l.sSliceArgument.uiSliceMode = threads > 1 ? SM_FIXEDSLCNUM_SLICE : SM_SINGLE_SLICE;
  l.sSliceArgument.uiSliceNum = threads;
  l.bVideoSignalTypePresent = true;
  l.uiVideoFormat = VF_UNDEF;
  l.bFullRange = false;
  l.bColorDescriptionPresent = true;
  l.uiColorPrimaries = CP_BT709;
  l.uiTransferCharacteristics = TRC_BT709;
  l.uiColorMatrix = CM_BT709;
  if (c->e->InitializeExt(&p)) { WelsDestroySVCEncoder(c->e); delete c; return nullptr; }
  int f = videoFormatI420;
  c->e->SetOption(ENCODER_OPTION_DATAFORMAT, &f);
  return c;
}

void pult_enc_rate(void *v, int fps, int bitrate) {
  Enc *c = (Enc *)v;
  float f = fps;
  c->e->SetOption(ENCODER_OPTION_FRAME_RATE, &f);
  SBitrateInfo b;
  b.iLayer = SPATIAL_LAYER_ALL;
  b.iBitrate = bitrate;
  c->e->SetOption(ENCODER_OPTION_BITRATE, &b);
}

// BT.709, ограниченный диапазон.
static inline uint8_t Y(int b, int g, int r) { return (uint8_t)((47 * r + 157 * g + 16 * b + 128 + 4096) >> 8); }
static inline uint8_t U(int b, int g, int r) { return (uint8_t)((-26 * r - 86 * g + 112 * b + 128 + 32768) >> 8); }
static inline uint8_t V(int b, int g, int r) { return (uint8_t)((112 * r - 102 * g - 10 * b + 128 + 32768) >> 8); }

static void convert(Enc *c, const uint8_t *s, int stride, int n) {
  const int w = c->w, h = c->h;
  uint8_t *y = c->yuv.data(), *u = y + w * h, *v = u + w * h / 4;
  std::vector<uint8_t> tmp;
  if (n > 1) { // среднее по квадратам n×n
    tmp.resize((size_t)w * h * 4);
    const int nn = n * n;
    for (int j = 0; j < h; j++)
      for (int i = 0; i < w; i++) {
        int a[3] = {nn / 2, nn / 2, nn / 2};
        for (int q = 0; q < n; q++) {
          const uint8_t *p = s + (size_t)(j * n + q) * stride + i * n * 4;
          for (int k = 0; k < n; k++, p += 4) { a[0] += p[0]; a[1] += p[1]; a[2] += p[2]; }
        }
        uint8_t *d = &tmp[((size_t)j * w + i) * 4];
        d[0] = a[0] / nn; d[1] = a[1] / nn; d[2] = a[2] / nn;
      }
    s = tmp.data(); stride = w * 4;
  }
  for (int j = 0; j < h; j++) {
    const uint8_t *p = s + (size_t)j * stride;
    uint8_t *d = y + (size_t)j * w;
    for (int i = 0; i < w; i++) d[i] = Y(p[i * 4], p[i * 4 + 1], p[i * 4 + 2]);
  }
  for (int j = 0; j < h / 2; j++) {
    const uint8_t *p = s + (size_t)j * 2 * stride, *q = p + stride;
    uint8_t *du = u + (size_t)j * (w / 2), *dv = v + (size_t)j * (w / 2);
    for (int i = 0; i < w / 2; i++) {
      int b = (p[i * 8] + p[i * 8 + 4] + q[i * 8] + q[i * 8 + 4] + 2) >> 2;
      int g = (p[i * 8 + 1] + p[i * 8 + 5] + q[i * 8 + 1] + q[i * 8 + 5] + 2) >> 2;
      int r = (p[i * 8 + 2] + p[i * 8 + 6] + q[i * 8 + 2] + q[i * 8 + 6] + 2) >> 2;
      du[i] = U(b, g, r); dv[i] = V(b, g, r);
    }
  }
}

int pult_enc_frame(void *v, const uint8_t *bgrx, int stride, int n, int idr, int64_t ms, uint8_t **out, int *len, int *key) {
  Enc *c = (Enc *)v;
  convert(c, bgrx, stride, n);
  if (idr) c->e->ForceIntraFrame(true);
  SSourcePicture pic;
  memset(&pic, 0, sizeof pic);
  pic.iPicWidth = c->w; pic.iPicHeight = c->h;
  pic.iColorFormat = videoFormatI420;
  pic.iStride[0] = c->w; pic.iStride[1] = pic.iStride[2] = c->w / 2;
  pic.pData[0] = c->yuv.data();
  pic.pData[1] = pic.pData[0] + c->w * c->h;
  pic.pData[2] = pic.pData[1] + c->w * c->h / 4;
  pic.uiTimeStamp = ms;
  SFrameBSInfo info;
  memset(&info, 0, sizeof info);
  int rc = c->e->EncodeFrame(&pic, &info);
  if (rc) return rc;
  c->out.clear();
  if (info.eFrameType != videoFrameTypeSkip)
    for (int i = 0; i < info.iLayerNum; i++) {
      const SLayerBSInfo &l = info.sLayerInfo[i];
      int z = 0;
      for (int k = 0; k < l.iNalCount; k++) z += l.pNalLengthInByte[k];
      c->out.insert(c->out.end(), l.pBsBuf, l.pBsBuf + z);
    }
  *out = c->out.data(); *len = (int)c->out.size();
  *key = info.eFrameType == videoFrameTypeIDR;
  return 0;
}

void pult_enc_free(void *v) {
  Enc *c = (Enc *)v;
  c->e->Uninitialize();
  WelsDestroySVCEncoder(c->e);
  delete c;
}
