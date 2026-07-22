<#
  test-proxies.ps1 — 测试 SockNet 各线路的本地 HTTP 代理

  用法（在 build\bin 目录，PowerShell 中）：
    .\test-proxies.ps1              # 逐条测试：出口公网 IP + 延迟
    .\test-proxies.ps1 -Speed       # 额外做下行测速（每条下载 ~10MB）
    .\test-proxies.ps1 -Timeout 30  # 自定义单条超时秒数

  依赖：config.json（同目录）、curl.exe（Windows 10/11 自带）。
  它读取 config.json 里每条线路的本地端口，逐一通过该 HTTP 代理访问网络，
  验证代理是否可用、经上游出口的公网 IP、以及延迟 / 下行速度。
#>
param(
  [switch]$Speed,
  [int]$Timeout = 20
)

$ErrorActionPreference = 'SilentlyContinue'
$ipUrl    = 'https://www.chinadong.net/api/getip'
$ipUrlAlt = 'https://api.ipify.org'
$speedUrl = 'https://speed.cloudflare.com/__down?bytes=10000000'  # 10 MB

$cfgPath = Join-Path $PSScriptRoot 'config.json'
if (-not (Test-Path $cfgPath)) {
  Write-Host "找不到 config.json（应与本脚本、SockNet.exe 同目录）" -ForegroundColor Red
  exit 1
}
$cfg = Get-Content $cfgPath -Raw | ConvertFrom-Json

function Get-ProxyUrl($inst) {
  $port = $inst.listen.port
  if ($inst.listen.auth) {
    $u = $inst.listen.auth.username; $p = $inst.listen.auth.password
    return "http://${u}:${p}@127.0.0.1:$port"
  }
  return "http://127.0.0.1:$port"
}

Write-Host ""
Write-Host "SockNet 代理测试 — 共 $($cfg.instances.Count) 条线路" -ForegroundColor Cyan
Write-Host ("单条超时 {0}s{1}" -f $Timeout, $(if ($Speed) { '，含测速' } else { '' })) -ForegroundColor DarkGray
Write-Host ""

$rows = @()
foreach ($inst in $cfg.instances) {
  $proxy = Get-ProxyUrl $inst
  $port  = $inst.listen.port

  # 1) 出口公网 IP + 延迟
  $sw = [System.Diagnostics.Stopwatch]::StartNew()
  $ip = & curl.exe -s --max-time $Timeout -x $proxy $ipUrl 2>$null
  if (-not $ip) { $ip = & curl.exe -s --max-time $Timeout -x $proxy $ipUrlAlt 2>$null }
  $sw.Stop()
  $ok = ($LASTEXITCODE -eq 0 -and $ip)
  $ip = if ($ip) { $ip.Trim() } else { '' }

  # 2) 可选测速
  $mbps = ''
  if ($Speed -and $ok) {
    $s2 = [System.Diagnostics.Stopwatch]::StartNew()
    $bytes = & curl.exe -s --max-time ([Math]::Max($Timeout,30)) -x $proxy -o NUL -w '%{size_download}' $speedUrl 2>$null
    $s2.Stop()
    $sec = [Math]::Max($s2.Elapsed.TotalSeconds, 0.001)
    if ($bytes -match '^\d+$' -and [int64]$bytes -gt 0) {
      $mbps = [Math]::Round(([int64]$bytes * 8) / $sec / 1MB, 1)
    }
  }

  $rows += [pscustomobject]@{
    '线路'   = $inst.name
    '本地代理' = "127.0.0.1:$port"
    '状态'   = if ($ok) { 'OK' } else { '失败' }
    '出口IP' = if ($ok) { $ip } else { '-' }
    '延迟ms' = if ($ok) { $sw.ElapsedMilliseconds } else { '-' }
    '下行Mbps' = if ($Speed) { if ($mbps -ne '') { $mbps } else { '-' } } else { '(未测)' }
  }

  $color = if ($ok) { 'Green' } else { 'Red' }
  Write-Host ("  {0,-26} {1,-18} {2}" -f $inst.name, "127.0.0.1:$port", $(if ($ok) { "OK  $ip  ($($sw.ElapsedMilliseconds)ms)" } else { '失败（代理未启动或上游未连通）' })) -ForegroundColor $color
}

Write-Host ""
$rows | Format-Table -AutoSize
$okCount = ($rows | Where-Object { $_.'状态' -eq 'OK' }).Count
Write-Host ("汇总：{0}/{1} 条线路可用" -f $okCount, $rows.Count) -ForegroundColor Cyan
if ($okCount -lt $rows.Count) {
  Write-Host "失败的线路：请确认 SockNet 已在该端口启动、且对应 SSH 上游填了正确的账号/密码或私钥。" -ForegroundColor Yellow
}
