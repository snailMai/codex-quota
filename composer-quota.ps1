param([switch]$Verify, [long]$LocateHost)
if (!$Verify -and !$LocateHost) {
    & (Join-Path $PSScriptRoot 'launch.cmd')
    return
}
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing,System.Windows.Forms,System.Runtime.WindowsRuntime
Add-Type -Path (Join-Path $PSScriptRoot 'QuotaStrip.cs') -ReferencedAssemblies System.Drawing,System.Windows.Forms
[void][QuotaStrip]::SetThreadDpiAwarenessContext([IntPtr](-4))
$null = [Windows.Media.Ocr.OcrEngine,Windows.Foundation,ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder,Windows.Foundation,ContentType=WindowsRuntime]
$null = [Windows.Globalization.Language,Windows.Globalization,ContentType=WindowsRuntime]
$ocr = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage([Windows.Globalization.Language]::new('en-US'))
if (!$ocr) { $ocr = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages() }
if (!$ocr) { throw 'Windows OCR language unavailable.' }
$asTask = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetGenericArguments().Count -eq 1 -and
    $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'
} | Select-Object -First 1
function Wait-Result($operation, $resultType) {
    $task = $asTask.MakeGenericMethod($resultType).Invoke($null, @($operation))
    $task.GetAwaiter().GetResult()
}
function Read-Toolbar($bitmap) {
    $buffer = [IO.MemoryStream]::new()
    try {
        $bitmap.Save($buffer, [Drawing.Imaging.ImageFormat]::Png)
        $buffer.Position = 0
        $stream = [System.IO.WindowsRuntimeStreamExtensions]::AsRandomAccessStream($buffer)
        $decoder = Wait-Result ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
        $pixels = Wait-Result ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap,Windows.Foundation,ContentType=WindowsRuntime])
        try {
            Wait-Result ($ocr.RecognizeAsync($pixels)) ([Windows.Media.Ocr.OcrResult,Windows.Foundation,ContentType=WindowsRuntime])
        } finally { $pixels.Dispose() }
    } finally { if ($stream) { $stream.Dispose() }; $buffer.Dispose() }
}
function Find-Placement($hostWindow, $oldBounds, [switch]$CheckPixels, [hashtable]$cache) {
    $scale = [QuotaStrip]::GetDpiForWindow($hostWindow) / 96.0
    $rect = [QuotaStrip+RectangleEdges]::new()
    if (!([QuotaStrip]::GetClientRect($hostWindow, [ref]$rect))) { return }
    $width = [Math]::Min($rect.Right, [Windows.Media.Ocr.OcrEngine]::MaxImageDimension)
    $left = [int](($rect.Right - $width) / 2)
    $height = [Math]::Min($rect.Bottom, [int](135 * $scale))
    if ($height -lt 10 -or $width -lt 80) { return }
    $top = $rect.Bottom - $height
    $overlay = [Drawing.Rectangle]::Empty
    if ($oldBounds) {
        $overlay = [Drawing.Rectangle]::new(($oldBounds.X-$left),($oldBounds.Y-$top),$oldBounds.Width,$oldBounds.Height)
    }
    if (!$cache) {
        $bitmap = [Drawing.Bitmap]::new($width,$height)
    } else {
        if (!$cache.Bitmap -or $cache.Bitmap.Width -ne $width -or $cache.Bitmap.Height -ne $height) {
            if ($cache.Bitmap) { $cache.Bitmap.Dispose() }
            $cache.Bitmap = [Drawing.Bitmap]::new($width,$height)
            $cache.Row = [int[]]::new($width)
            $cache.Signature = $null
            $cache.Placement = $null
            $cache.Band = $null
        }
        $bitmap = $cache.Bitmap
    }
    try {
        if (![QuotaStrip]::CaptureToolbar($hostWindow,$bitmap,$left,$top)) {
            if ($cache) { $cache.Signature = $null; $cache.Placement = $null; $cache.Band = $null }
            return
        }
        if ($cache) {
            $geometry = "$hostWindow/${left}/${top}/$scale"
            $band = [Drawing.Rectangle]::new(0,0,$width,$height)
            if ($cache.Band -and $cache.Geometry -eq $geometry) { $band = $cache.Band }
            $fingerprint = [QuotaStrip]::ToolbarFingerprint($bitmap, $band, $overlay, $cache.Row)
            $signature = "$geometry/$band/$fingerprint"
            $now = [DateTime]::UtcNow
            if ($cache.Signature -eq $signature -and $now -lt $cache.RecheckAfter) {
                return $cache.Placement
            }
            $cache.Signature = $signature
            $cache.RecheckAfter = $now.AddSeconds(15)
            $cache.Placement = $null
            $cache.Band = $null
            $cache.Geometry = $geometry
        }
        $result = Read-Toolbar $bitmap
        $matchesFound = foreach ($line in $result.Lines) {
            if ($line.Text -notmatch '(?i)GPT\s*[-\u2013.]?\s*\d') { continue }
            foreach ($word in $line.Words) {
                if ($word.Text -match '^(?i:GPT)(?:[-\u2013.]?\d|$)') { $word.BoundingRect }
            }
        }
        $anchor = $matchesFound | Sort-Object Y -Descending | Select-Object -First 1
        if (!$anchor) { return }
        if ($CheckPixels) {
            $row = @($result.Lines.Words | Where-Object {
                $_.BoundingRect.X -lt $anchor.X -and
                $_.BoundingRect.X -gt $anchor.X - 360*$scale -and
                [Math]::Abs(($_.BoundingRect.Y + $_.BoundingRect.Height/2) - ($anchor.Y + $anchor.Height/2)) -lt 8*$scale
            } | Sort-Object { $_.BoundingRect.X })
            $text = ($row.Text -join '') -replace '\s',''
            # Windows OCR sometimes reads the lowercase L in Weekly as a capital I.
            return ($text -match '(?i)5[-\u2010-\u2014]?hour\W*\d{1,3}[%\uFF05].*Week[li]y\W*\d{1,3}[%\uFF05]')
        }
        $right = [int]($anchor.X - 9*$scale)
        $center = [int]($anchor.Y + $anchor.Height / 2)
        $y = [int]($center - 10*$scale)
        $h = [int](20*$scale)
        if ($right -lt 1 -or $y -lt 0 -or $y+$h -ge $height) { return }
        if ($cache) {
            # Ignore changing chat text, unrelated controls and the quota strip itself.
            $bandLeft = [Math]::Max(0, $right - [int](340*$scale))
            $bandRight = [Math]::Min($width, [int][Math]::Ceiling($anchor.Right))
            $cache.Band = [Drawing.Rectangle]::new($bandLeft,$y,($bandRight-$bandLeft),$h)
        }
        $gaps = if ($LocateHost) { @(9,24) } else { @(9) }
        foreach ($gap in $gaps) {
            $right = [int]($anchor.X - $gap*$scale)
            if ($right -lt 1) { continue }
            $background = $bitmap.GetPixel($right,$center)
            foreach ($logicalWidth in 340,184) {
                $w = [int]($logicalWidth*$scale)
                $x = $right-$w
                if ($x -lt 0) { continue }
                $area = [Drawing.Rectangle]::new($x,$y,$w,$h)
                if ([QuotaStrip]::IsToolbarAreaClear($bitmap,$area,$overlay,$background)) {
                    $placement = @{ Rect=[Drawing.Rectangle]::new(($x+$left),($y+$top),$w,$h); Color=$background; Scale=$scale; Dates=($logicalWidth -eq 340); Anchor=$anchor }
                    if ($cache) { $cache.Placement = $placement }
                    return $placement
                }
            }
        }
    } finally { if (!$cache) { $bitmap.Dispose() } }
}

if ($LocateHost) {
    $placement = Find-Placement ([IntPtr]$LocateHost) $null
    if ($placement) {
        $r = $placement.Rect
        $hostRect = [QuotaStrip+RectangleEdges]::new()
        if (![QuotaStrip]::GetClientRect(([IntPtr]$LocateHost), [ref]$hostRect)) { exit }
        $captureWidth = [Math]::Min($hostRect.Right, [Windows.Media.Ocr.OcrEngine]::MaxImageDimension)
        $captureHeight = [Math]::Min($hostRect.Bottom, [int](135 * $placement.Scale))
        $a = $placement.Anchor
        [Console]::WriteLine((@{
            X=$r.X; Y=$r.Y; Width=$r.Width; Height=$r.Height; Dates=$placement.Dates
            Background=([int]$placement.Color.R -bor ([int]$placement.Color.G -shl 8) -bor ([int]$placement.Color.B -shl 16))
            AnchorX=[int][Math]::Floor($a.X+([int](($hostRect.Right-$captureWidth)/2)))
            AnchorY=[int][Math]::Floor($a.Y+$hostRect.Bottom-$captureHeight)
            AnchorWidth=[int][Math]::Ceiling($a.Width)
            AnchorHeight=[int][Math]::Ceiling($a.Height)
        } | ConvertTo-Json -Compress))
    }
    exit
}

$verifyEnd = [DateTime]::UtcNow.AddSeconds(18)
do {
    $hosts = @(Get-Process ChatGPT,Codex -ErrorAction SilentlyContinue | Where-Object MainWindowHandle -ne 0)
    $active = [QuotaStrip]::GetForegroundWindow()
    $app = $hosts | Where-Object MainWindowHandle -eq $active | Select-Object -First 1
    if (!$app) { $app = $hosts | Where-Object { ![QuotaStrip]::IsIconic($_.MainWindowHandle) } | Select-Object -First 1 }
    if ($app -and (Find-Placement $app.MainWindowHandle $null -CheckPixels)) {
        'Verified screen pixels: 5-hour and Weekly percentages to the left of the model.'
        return
    }
    Start-Sleep -Milliseconds 600
} while ([DateTime]::UtcNow -lt $verifyEnd)
throw 'Quota labels and model were not visible together on screen.'
