// Extensión nativa de Shell de Windows (IThumbnailProvider) para archivos .vaiz
// Compilable con g++ (MinGW-w64), cero dependencias externas.
// Lee thumbnail.png (almacenado sin comprimir / método ZIP Store) directamente
// desde el IStream del archivo .vaiz y lo entrega al Explorador con GDI+.

#ifndef UNICODE
#define UNICODE
#endif
#ifndef _UNICODE
#define _UNICODE
#endif

#include <windows.h>
#include <objbase.h>
#include <shlobj.h>
#include <shlwapi.h>
#include <initguid.h>
#include <thumbcache.h>
#include <propsys.h>
#include <gdiplus.h>
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

// CLSID único para VAIZThumbnailProvider: {8F3E1B2A-7C4D-4E91-9A55-2B6D4E8C1A01}
static const CLSID CLSID_VaizThumbnailProvider = {
    0x8f3e1b2a, 0x7c4d, 0x4e91, {0x9a, 0x55, 0x2b, 0x6d, 0x4e, 0x8c, 0x1a, 0x01}
};
static const wchar_t* kCLSIDStr = L"{8F3E1B2A-7C4D-4E91-9A55-2B6D4E8C1A01}";
static const wchar_t* kThumbProviderGUID = L"{E357FCCD-A995-4576-B01F-234630154E96}";

static HINSTANCE g_hInst = nullptr;
static long g_cDllRef = 0;

// Lee un ZIP desde IStream buscando únicamente la entrada "thumbnail.png" guardada con método Store (0).
static bool ExtractStoredThumbnailFromStream(IStream* pStream, std::vector<uint8_t>& outPNG) {
    if (!pStream) return false;
    LARGE_INTEGER zero = {};
    if (FAILED(pStream->Seek(zero, STREAM_SEEK_SET, nullptr))) return false;

    const char* targetName = "thumbnail.png";
    const size_t targetLen = 13;

    // Recorrer cabeceras locales ZIP (0x04034B50)
    for (int safety = 0; safety < 64; ++safety) {
        uint8_t hdr[30];
        ULONG read = 0;
        if (FAILED(pStream->Read(hdr, 30, &read)) || read != 30) break;

        uint32_t sig = 0;
        memcpy(&sig, hdr, 4);
        if (sig != 0x04034B50) break;

        uint16_t method = 0, nameLen = 0, extraLen = 0;
        uint32_t compSize = 0, uncompSize = 0;
        memcpy(&method, hdr + 8, 2);
        memcpy(&compSize, hdr + 18, 4);
        memcpy(&uncompSize, hdr + 22, 4);
        memcpy(&nameLen, hdr + 26, 2);
        memcpy(&extraLen, hdr + 28, 2);

        std::string name(nameLen, '\0');
        if (nameLen > 0) {
            if (FAILED(pStream->Read(&name[0], nameLen, &read)) || read != nameLen) break;
        }
        if (extraLen > 0) {
            LARGE_INTEGER skip = {};
            skip.QuadPart = extraLen;
            pStream->Seek(skip, STREAM_SEEK_CUR, nullptr);
        }

        if (name.size() == targetLen && name == targetName && method == 0 && uncompSize > 0 && uncompSize < 16 * 1024 * 1024) {
            outPNG.resize(uncompSize);
            ULONG total = 0;
            while (total < uncompSize) {
                ULONG chunk = 0;
                if (FAILED(pStream->Read(outPNG.data() + total, uncompSize - total, &chunk)) || chunk == 0) {
                    outPNG.clear();
                    return false;
                }
                total += chunk;
            }
            return true;
        }

        // Saltar datos de esta entrada y seguir buscando
        LARGE_INTEGER skipData = {};
        skipData.QuadPart = compSize;
        if (FAILED(pStream->Seek(skipData, STREAM_SEEK_CUR, nullptr))) break;
    }
    return false;
}

class VaizThumbnailProvider : public IInitializeWithStream, public IThumbnailProvider {
public:
    VaizThumbnailProvider() : m_cRef(1), m_pStream(nullptr) {
        InterlockedIncrement(&g_cDllRef);
    }
    ~VaizThumbnailProvider() {
        if (m_pStream) m_pStream->Release();
        InterlockedDecrement(&g_cDllRef);
    }

    // IUnknown
    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        *ppv = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_IThumbnailProvider)) {
            *ppv = static_cast<IThumbnailProvider*>(this);
        } else if (IsEqualIID(riid, IID_IInitializeWithStream)) {
            *ppv = static_cast<IInitializeWithStream*>(this);
        } else {
            return E_NOINTERFACE;
        }
        AddRef();
        return S_OK;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override {
        return InterlockedIncrement(&m_cRef);
    }
    IFACEMETHODIMP_(ULONG) Release() override {
        ULONG cRef = InterlockedDecrement(&m_cRef);
        if (cRef == 0) delete this;
        return cRef;
    }

    // IInitializeWithStream
    IFACEMETHODIMP Initialize(IStream* pStream, DWORD) override {
        if (m_pStream) return HRESULT_FROM_WIN32(ERROR_ALREADY_INITIALIZED);
        m_pStream = pStream;
        if (m_pStream) m_pStream->AddRef();
        return S_OK;
    }

    // IThumbnailProvider
    IFACEMETHODIMP GetThumbnail(UINT cx, HBITMAP* phbmp, WTS_ALPHATYPE* pdwAlpha) override {
        if (!phbmp || !pdwAlpha || !m_pStream) return E_INVALIDARG;
        *phbmp = nullptr;
        *pdwAlpha = WTSAT_ARGB;

        std::vector<uint8_t> pngBytes;
        if (!ExtractStoredThumbnailFromStream(m_pStream, pngBytes)) {
            return E_FAIL;
        }

        IStream* pMemStream = SHCreateMemStream(pngBytes.data(), static_cast<UINT>(pngBytes.size()));
        if (!pMemStream) return E_OUTOFMEMORY;

        Gdiplus::GdiplusStartupInput startupInput;
        ULONG_PTR token = 0;
        if (Gdiplus::GdiplusStartup(&token, &startupInput, nullptr) != Gdiplus::Ok) {
            pMemStream->Release();
            return E_FAIL;
        }

        HRESULT hr = E_FAIL;
        {
            Gdiplus::Bitmap srcBmp(pMemStream);
            if (srcBmp.GetLastStatus() == Gdiplus::Ok && srcBmp.GetWidth() > 0 && srcBmp.GetHeight() > 0) {
                UINT sw = srcBmp.GetWidth();
                UINT sh = srcBmp.GetHeight();
                UINT dw = cx;
                UINT dh = cx;
                if (sw >= sh) {
                    dh = (sh * cx) / sw;
                } else {
                    dw = (sw * cx) / sh;
                }
                if (dw < 1) dw = 1;
                if (dh < 1) dh = 1;

                Gdiplus::Bitmap dstBmp(static_cast<INT>(dw), static_cast<INT>(dh), PixelFormat32bppARGB);
                Gdiplus::Graphics g(&dstBmp);
                g.SetInterpolationMode(Gdiplus::InterpolationModeHighQualityBicubic);
                g.DrawImage(&srcBmp, 0, 0, static_cast<INT>(dw), static_cast<INT>(dh));

                if (dstBmp.GetHBITMAP(Gdiplus::Color(0, 0, 0, 0), phbmp) == Gdiplus::Ok) {
                    hr = S_OK;
                }
            }
        }

        Gdiplus::GdiplusShutdown(token);
        pMemStream->Release();
        return hr;
    }

private:
    long m_cRef;
    IStream* m_pStream;
};

class ClassFactory : public IClassFactory {
public:
    ClassFactory() : m_cRef(1) { InterlockedIncrement(&g_cDllRef); }
    ~ClassFactory() { InterlockedDecrement(&g_cDllRef); }

    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        *ppv = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_IClassFactory)) {
            *ppv = static_cast<IClassFactory*>(this);
            AddRef();
            return S_OK;
        }
        return E_NOINTERFACE;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override { return InterlockedIncrement(&m_cRef); }
    IFACEMETHODIMP_(ULONG) Release() override {
        ULONG cRef = InterlockedDecrement(&m_cRef);
        if (cRef == 0) delete this;
        return cRef;
    }
    IFACEMETHODIMP CreateInstance(IUnknown* pUnkOuter, REFIID riid, void** ppv) override {
        if (pUnkOuter) return CLASS_E_NOAGGREGATION;
        auto* p = new (std::nothrow) VaizThumbnailProvider();
        if (!p) return E_OUTOFMEMORY;
        HRESULT hr = p->QueryInterface(riid, ppv);
        p->Release();
        return hr;
    }
    IFACEMETHODIMP LockServer(BOOL fLock) override {
        if (fLock) InterlockedIncrement(&g_cDllRef);
        else InterlockedDecrement(&g_cDllRef);
        return S_OK;
    }

private:
    long m_cRef;
};

static bool SetRegKeyValue(HKEY root, const wchar_t* subKey, const wchar_t* valueName, const wchar_t* data) {
    HKEY hKey = nullptr;
    if (RegCreateKeyExW(root, subKey, 0, nullptr, 0, KEY_WRITE, nullptr, &hKey, nullptr) != ERROR_SUCCESS) {
        return false;
    }
    DWORD size = static_cast<DWORD>((wcslen(data) + 1) * sizeof(wchar_t));
    LONG res = RegSetValueExW(hKey, valueName, 0, REG_SZ, reinterpret_cast<const BYTE*>(data), size);
    RegCloseKey(hKey);
    return res == ERROR_SUCCESS;
}

extern "C" {

BOOL APIENTRY DllMain(HINSTANCE hInstance, DWORD dwReason, LPVOID) {
    if (dwReason == DLL_PROCESS_ATTACH) {
        g_hInst = hInstance;
        DisableThreadLibraryCalls(hInstance);
    }
    return TRUE;
}

HRESULT STDAPICALLTYPE DllGetClassObject(REFCLSID rclsid, REFIID riid, void** ppv) {
    if (!IsEqualCLSID(rclsid, CLSID_VaizThumbnailProvider)) {
        return CLASS_E_CLASSNOTAVAILABLE;
    }
    auto* factory = new (std::nothrow) ClassFactory();
    if (!factory) return E_OUTOFMEMORY;
    HRESULT hr = factory->QueryInterface(riid, ppv);
    factory->Release();
    return hr;
}

HRESULT STDAPICALLTYPE DllCanUnloadNow() {
    return g_cDllRef > 0 ? S_FALSE : S_OK;
}

HRESULT STDAPICALLTYPE DllRegisterServer() {
    wchar_t modulePath[MAX_PATH] = {};
    if (GetModuleFileNameW(g_hInst, modulePath, MAX_PATH) == 0) {
        return HRESULT_FROM_WIN32(GetLastError());
    }

    std::wstring clsidKey = std::wstring(L"CLSID\\") + kCLSIDStr;
    std::wstring inprocKey = clsidKey + L"\\InprocServer32";
    std::wstring extKey = std::wstring(L".vaiz\\ShellEx\\") + kThumbProviderGUID;

    if (!SetRegKeyValue(HKEY_CLASSES_ROOT, clsidKey.c_str(), nullptr, L"VAIZ Thumbnail Provider")) return E_FAIL;
    if (!SetRegKeyValue(HKEY_CLASSES_ROOT, inprocKey.c_str(), nullptr, modulePath)) return E_FAIL;
    if (!SetRegKeyValue(HKEY_CLASSES_ROOT, inprocKey.c_str(), L"ThreadingModel", L"Apartment")) return E_FAIL;
    if (!SetRegKeyValue(HKEY_CLASSES_ROOT, extKey.c_str(), nullptr, kCLSIDStr)) return E_FAIL;

    SHChangeNotify(SHCNE_ASSOCCHANGED, SHCNF_IDLIST, nullptr, nullptr);
    return S_OK;
}

HRESULT STDAPICALLTYPE DllUnregisterServer() {
    std::wstring clsidKey = std::wstring(L"CLSID\\") + kCLSIDStr;
    std::wstring extKey = std::wstring(L".vaiz\\ShellEx\\") + kThumbProviderGUID;
    RegDeleteTreeW(HKEY_CLASSES_ROOT, extKey.c_str());
    RegDeleteTreeW(HKEY_CLASSES_ROOT, clsidKey.c_str());
    SHChangeNotify(SHCNE_ASSOCCHANGED, SHCNF_IDLIST, nullptr, nullptr);
    return S_OK;
}

} // extern "C"
