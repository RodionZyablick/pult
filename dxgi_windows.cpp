//go:build h264

// Захват экрана через DXGI Desktop Duplication: кадр отдаёт видеокарта.
#include "dxgi_windows.h"
#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <cstring>

template <class T> static void drop(T *&p) { if (p) { p->Release(); p = nullptr; } }

struct Dup {
  ID3D11Device *dev = nullptr;
  ID3D11DeviceContext *ctx = nullptr;
  IDXGIOutputDuplication *dup = nullptr;
  ID3D11Texture2D *stage = nullptr;
  int w, h;
};

void pult_dup_close(void *v) {
  Dup *d = (Dup *)v;
  drop(d->stage); drop(d->dup); drop(d->ctx); drop(d->dev);
  delete d;
}

void *pult_dup_open(int x, int y, int w, int h, long *err) {
  IDXGIFactory1 *f = nullptr;
  *err = CreateDXGIFactory1(__uuidof(IDXGIFactory1), (void **)&f);
  if (FAILED(*err)) return nullptr;
  Dup *d = new Dup;
  d->w = w; d->h = h;
  bool ok = false;
  *err = DXGI_ERROR_NOT_FOUND;
  IDXGIAdapter1 *a = nullptr;
  for (UINT i = 0; !ok && f->EnumAdapters1(i, &a) == S_OK; i++) {
    IDXGIOutput *o = nullptr;
    for (UINT j = 0; !ok && a->EnumOutputs(j, &o) == S_OK; j++) {
      DXGI_OUTPUT_DESC od;
      if (o->GetDesc(&od) == S_OK && od.AttachedToDesktop && od.DesktopCoordinates.left == x && od.DesktopCoordinates.top == y &&
          (od.Rotation == DXGI_MODE_ROTATION_IDENTITY || od.Rotation == DXGI_MODE_ROTATION_UNSPECIFIED)) {
        IDXGIOutput1 *o1 = nullptr;
        *err = D3D11CreateDevice(a, D3D_DRIVER_TYPE_UNKNOWN, nullptr, 0, nullptr, 0, D3D11_SDK_VERSION, &d->dev, nullptr, &d->ctx);
        if (SUCCEEDED(*err)) *err = o->QueryInterface(__uuidof(IDXGIOutput1), (void **)&o1);
        if (SUCCEEDED(*err)) *err = o1->DuplicateOutput(d->dev, &d->dup);
        if (SUCCEEDED(*err)) {
          DXGI_OUTDUPL_DESC dd;
          d->dup->GetDesc(&dd);
          D3D11_TEXTURE2D_DESC t;
          memset(&t, 0, sizeof t);
          t.Width = dd.ModeDesc.Width; t.Height = dd.ModeDesc.Height;
          t.MipLevels = t.ArraySize = 1;
          t.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
          t.SampleDesc.Count = 1;
          t.Usage = D3D11_USAGE_STAGING;
          t.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
          if ((int)t.Width != w || (int)t.Height != h) *err = DXGI_ERROR_INVALID_CALL;
          else *err = d->dev->CreateTexture2D(&t, nullptr, &d->stage);
          ok = SUCCEEDED(*err);
        }
        drop(o1);
        if (!ok) { drop(d->stage); drop(d->dup); drop(d->ctx); drop(d->dev); }
      }
      drop(o);
    }
    drop(a);
  }
  drop(f);
  if (!ok) { pult_dup_close(d); return nullptr; }
  return d;
}

int pult_dup_grab(void *v, uint8_t *dst, int stride) {
  Dup *d = (Dup *)v;
  DXGI_OUTDUPL_FRAME_INFO fi;
  IDXGIResource *r = nullptr;
  HRESULT hr = d->dup->AcquireNextFrame(0, &fi, &r);
  if (hr == DXGI_ERROR_WAIT_TIMEOUT) return 0;
  if (FAILED(hr)) return -1;
  int got = 0;
  if (fi.LastPresentTime.QuadPart != 0) { // иначе сдвинулся только курсор
    ID3D11Texture2D *t = nullptr;
    got = -1;
    if (SUCCEEDED(r->QueryInterface(__uuidof(ID3D11Texture2D), (void **)&t))) {
      d->ctx->CopyResource(d->stage, t);
      drop(t);
      got = 1;
    }
  }
  drop(r);
  d->dup->ReleaseFrame();
  if (got != 1) return got;
  D3D11_MAPPED_SUBRESOURCE m;
  if (FAILED(d->ctx->Map(d->stage, 0, D3D11_MAP_READ, 0, &m))) return -1;
  for (int y = 0; y < d->h; y++) memcpy(dst + (size_t)y * stride, (uint8_t *)m.pData + (size_t)y * m.RowPitch, (size_t)d->w * 4);
  d->ctx->Unmap(d->stage, 0);
  return 1;
}
