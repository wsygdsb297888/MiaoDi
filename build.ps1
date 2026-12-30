# 喵递 MiaoDi 一键构建脚本（Windows）
# 用法：右键用 PowerShell 运行，或在终端执行  .\build.ps1
# 可选参数：.\build.ps1 -SkipTests   （跳过 go test 加快打包）
param(
    [switch]$SkipTests
)

$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot

# 1. 定位 Go：优先 PATH，其次常见便携路径
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($goCmd) {
    $go = $goCmd.Source
} elseif (Test-Path 'D:\Tools\Go\bin\go.exe') {
    $go = 'D:\Tools\Go\bin\go.exe'
} elseif (Test-Path 'C:\Program Files\Go\bin\go.exe') {
    $go = 'C:\Program Files\Go\bin\go.exe'
} else {
    Write-Host '[错误] 找不到 Go，请安装 Go 1.27+ 或把 go 加入 PATH' -ForegroundColor Red
    exit 1
}
Write-Host "使用 Go: $go" -ForegroundColor Cyan

$env:CGO_ENABLED = '0'
# Go 1.27 默认启用实验性的 encoding/json/v2，会多链入约 490 KB 机器码；
# 本项目只做简单 JSON 读写，退回经典 encoding/json 实现可明显减小体积。
$env:GOEXPERIMENT = 'nojsonv2'

# 2. 格式化与静态检查
Write-Host '[1/5] go vet 静态检查...' -ForegroundColor Yellow
& $go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

# 3. 测试
if (-not $SkipTests) {
    Write-Host '[2/5] go test 全量测试...' -ForegroundColor Yellow
    & $go test ./... -count=1
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else {
    Write-Host '[2/5] 已跳过测试' -ForegroundColor DarkGray
}

# 4. 像素图标与 PE 资源段
Write-Host '[3/5] 生成像素图标与 rsrc.syso...' -ForegroundColor Yellow
& $go run ./cmd/icon
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
& $go run github.com/akavel/rsrc@v0.10.2 -ico internal/tray/icon.ico -o rsrc.syso -arch amd64
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

# 5. 精简编译（不启 HTTP/2、去符号表、去路径与构建ID、GUI 子系统免黑窗）
Write-Host '[4/5] 编译 MiaoDi.exe（精简参数）...' -ForegroundColor Yellow
New-Item -ItemType Directory -Force -Path dist | Out-Null
& $go build -tags nethttpomithttp2 -trimpath -ldflags '-s -w -H windowsgui -buildid=' -o dist\MiaoDi.exe .
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host '[5/5] 编译 verify.exe（命令行诊断工具，保留控制台）...' -ForegroundColor Yellow
& $go build -trimpath -ldflags '-s -w -buildid=' -o dist\verify.exe ./cmd/verify
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$mainSize = (Get-Item dist\MiaoDi.exe).Length
$verSize = (Get-Item dist\verify.exe).Length
Write-Host ("完成！ dist\MiaoDi.exe = {0:N2} MB ({1} 字节)" -f ($mainSize / 1MB), $mainSize) -ForegroundColor Green
Write-Host ("      dist\verify.exe = {0:N2} MB ({1} 字节)" -f ($verSize / 1MB), $verSize) -ForegroundColor Green
