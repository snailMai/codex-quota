param(
    [string]$Go = 'go.exe',
    [string]$OutputDirectory = (Join-Path $PSScriptRoot 'dist')
)

$ErrorActionPreference = 'Stop'
$compiler = (Get-Command $Go -CommandType Application).Source
$cache = Join-Path $PSScriptRoot '.tmp/native-quota/build-cache'
$null = New-Item -ItemType Directory -Force $OutputDirectory,$cache
$dist = (Resolve-Path -LiteralPath $OutputDirectory).Path
$env:GOCACHE = $cache
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'
$output = Join-Path $dist 'codex-quota.exe'
$locator = Join-Path $dist 'quota-locate.exe'
$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
$winmd = Join-Path $env:WINDIR 'System32\WinMetadata'
$frameworkAssemblies = Join-Path $env:WINDIR 'Microsoft.NET\assembly\GAC_MSIL'
$references = @('/reference:System.Drawing.dll', '/reference:System.Windows.Forms.dll')
$references += foreach ($name in 'System.Runtime','System.Runtime.WindowsRuntime','System.Runtime.InteropServices.WindowsRuntime') {
    $assembly = Get-ChildItem -LiteralPath (Join-Path $frameworkAssemblies $name) -Filter "$name.dll" -Recurse -File | Select-Object -First 1
    if (!$assembly) { throw "Missing .NET Framework assembly: $name" }
    '/reference:' + $assembly.FullName
}
$references += foreach ($namespace in 'Foundation','Globalization','Graphics','Media','Storage') {
    '/reference:' + (Join-Path $winmd "Windows.$namespace.winmd")
}
$manifestPath = Join-Path $PSScriptRoot 'native/app.manifest'
& $csc /nologo /optimize+ /platform:x64 "/out:$locator" "/win32manifest:$manifestPath" @references (Join-Path $PSScriptRoot 'native/QuotaLocate.cs') (Join-Path $PSScriptRoot 'QuotaStrip.cs')
if ($LASTEXITCODE) { throw "OCR locator build exited with $LASTEXITCODE." }
$analysis = Join-Path $dist 'quota-analysis.exe'
& $csc /nologo /codepage:65001 /target:winexe /optimize+ /platform:x64 "/out:$analysis" "/win32manifest:$manifestPath" /reference:System.Drawing.dll /reference:System.Windows.Forms.dll /reference:System.Web.Extensions.dll /reference:System.Windows.Forms.DataVisualization.dll (Join-Path $PSScriptRoot 'native/UsageWindow.cs')
if ($LASTEXITCODE) { throw "Usage window build exited with $LASTEXITCODE." }
Copy-Item (Join-Path $PSScriptRoot 'native/usage/LICENSE-compress.txt') $dist
Push-Location (Join-Path $PSScriptRoot 'native')
try {
    & $compiler build -trimpath -ldflags '-s -w' -o (Join-Path $dist 'quota-usage.exe') ./usage
    if ($LASTEXITCODE) { throw "Usage engine build exited with $LASTEXITCODE." }
    & $compiler build -trimpath -ldflags '-s -w -H windowsgui' -o $output .
    if ($LASTEXITCODE) { throw "Go build exited with $LASTEXITCODE." }
} finally {
    Pop-Location
}

# Windows uses the manifest to enable layered child windows and per-monitor DPI.
if (!('QuotaNativeManifest' -as [type])) {
    Add-Type @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;

public static class QuotaNativeManifest
{
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern IntPtr BeginUpdateResource(string path, bool replaceAll);
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern bool UpdateResource(IntPtr handle, IntPtr type, IntPtr name,
        ushort language, byte[] bytes, uint length);
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern bool EndUpdateResource(IntPtr handle, bool discard);

    public static void Embed(string executable, byte[] manifest)
    {
        IntPtr update = BeginUpdateResource(executable, false);
        if (update == IntPtr.Zero) throw new Win32Exception();
        bool ok = UpdateResource(update, new IntPtr(24), new IntPtr(1), 0, manifest, (uint)manifest.Length);
        int error = Marshal.GetLastWin32Error();
        if (!EndUpdateResource(update, !ok)) throw new Win32Exception();
        if (!ok) throw new Win32Exception(error);
    }
}
'@
}
$manifest = [IO.File]::ReadAllBytes($manifestPath)
[QuotaNativeManifest]::Embed($output, $manifest)
