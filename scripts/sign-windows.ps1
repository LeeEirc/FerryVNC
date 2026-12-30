#requires -Version 7.0
# scripts/signwindows sends only the application, uninstaller and final setup.
param([Parameter(Mandatory)][string]$InputFile)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$origin = [uri]$env:SIGNPANEL_URL
if (-not $origin.IsAbsoluteUri -or $origin.Scheme -ne 'https' -or
    $origin.UserInfo -or $origin.AbsolutePath -ne '/' -or $origin.Query -or $origin.Fragment) {
    throw 'SIGNPANEL_URL must be an HTTPS origin.'
}
$api = $origin.GetLeftPart([UriPartial]::Authority) + '/api/v1/signs'
$request = @{
    Authentication = 'Bearer'
    Token = ConvertTo-SecureString $env:SIGNPANEL_API_TOKEN -AsPlainText -Force
    MaximumRedirection = 0
    TimeoutSec = 300
}
$file = Get-Item -LiteralPath $InputFile
if ($file -isnot [IO.FileInfo] -or $file.Length -eq 0 -or
    ($file.Name -cnotin 'FerryVNC.exe', 'Uninstall.exe' -and
     $file.Name -cnotmatch '^ferryvnc-\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?-windows-x64-setup\.exe$')) {
    throw 'Only FerryVNC.exe, Uninstall.exe and the FerryVNC setup executable may be signed.'
}
$job = Invoke-RestMethod @request -Uri $api -Method Post -Form @{ file = $file }
if ($job.id -cnotmatch '^job_[a-f0-9]{24}$') {
    throw 'SignPanel returned an invalid job ID.'
}
$url = "$api/$($job.id)"
$deadline = [DateTime]::UtcNow.AddMinutes(60)
while ($true) {
    $result = Invoke-RestMethod @request -Uri $url
    if ($result.status -eq 'succeeded') { break }
    if ($result.status -in 'failed', 'cancelled') { throw "Signing failed for $($file.Name)." }
    if ([DateTime]::UtcNow -ge $deadline) { throw 'SignPanel timed out.' }
    Start-Sleep -Seconds 5
}

# Preserve the extension for Authenticode. Replace the input only after all
# checks pass.
$temp = Join-Path $file.DirectoryName ([guid]::NewGuid().ToString('N') + $file.Extension)
try {
    Invoke-WebRequest @request -Uri "$url/download" -OutFile $temp
    if ((Get-Item -LiteralPath $temp).Length -ne [long]$result.size -or
        (Get-FileHash -LiteralPath $temp -Algorithm SHA256).Hash -ine $result.sha256) {
        throw 'SignPanel download failed size or SHA-256 verification.'
    }
    $signature = Get-AuthenticodeSignature -LiteralPath $temp
    if ($signature.Status -ne 'Valid' -or $signature.SignatureType -ne 'Authenticode') {
        throw "Invalid Authenticode signature for $($file.Name)."
    }
    Move-Item -LiteralPath $temp -Destination $file.FullName -Force
    Write-Host "Verified Authenticode signature for $($file.Name) ($($signature.SignerCertificate.Thumbprint))"
} finally {
    if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp }
}
