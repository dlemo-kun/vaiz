@echo off
REM Compila la extensión de miniaturas COM para Windows usando g++ (MinGW-w64)
if not exist "..\bin" mkdir "..\bin"
g++ -shared -O2 -std=c++17 -static -static-libgcc -static-libstdc++ ^
    vaiz_thumbnail.cpp vaiz_thumbnail.def ^
    -o ..\bin\vaiz_thumbnail.dll ^
    -lole32 -luuid -lgdi32 -lgdiplus -lshlwapi -ladvapi32 -lshell32
if %ERRORLEVEL% NEQ 0 (
    echo Error compilando vaiz_thumbnail.dll
    exit /b %ERRORLEVEL%
)
echo Listo! DLL generada en ..\bin\vaiz_thumbnail.dll
