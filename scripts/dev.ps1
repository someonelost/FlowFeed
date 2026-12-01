param([ValidateSet('start','stop','status')][string]$Action='start')
$ErrorActionPreference='Stop'
$taskRoot=Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $taskRoot
$taskState=Join-Path $taskRoot 'data/processes.json'
if($Action -eq 'stop') {
 if(Test-Path -LiteralPath $taskState){$taskProcesses=Get-Content -LiteralPath $taskState -Raw | ConvertFrom-Json;foreach($taskEntry in $taskProcesses){$taskRunning=Get-Process -Id $taskEntry.id -ErrorAction SilentlyContinue;if($taskRunning -and $taskRunning.Path -eq (Join-Path $taskRoot ('bin/'+$taskEntry.name+'.exe'))){Stop-Process -Id $taskRunning.Id}};Remove-Item -LiteralPath $taskState}
 Write-Output 'FlowFeed processes stopped; data and infrastructure volumes retained.';exit
}
if($Action -eq 'status'){if(Test-Path -LiteralPath $taskState){Get-Content -LiteralPath $taskState};docker compose ps;exit}
if(Test-Path -LiteralPath $taskState){throw 'Process state already exists. Run scripts/dev.ps1 status or stop first.'}
if(-not(Test-Path -LiteralPath .env)){Copy-Item -LiteralPath .env.example -Destination .env}
docker compose up -d mysql redis rabbitmq kafka
if($LASTEXITCODE -ne 0){throw 'Docker infrastructure failed'}
New-Item -ItemType Directory -Path 'data/logs','bin' -Force | Out-Null
$taskDeadline=(Get-Date).AddMinutes(3)
do {docker compose exec -T mysql mysqladmin ping -h localhost --silent 2>$null | Out-Null;if($LASTEXITCODE -eq 0){break};Start-Sleep -Seconds 2} while((Get-Date) -lt $taskDeadline)
go run ./cmd/migrate
if($LASTEXITCODE -ne 0){throw 'Migration failed'}
foreach($taskCommand in @('api','worker','dispatcher','consumer')){go build -o ('bin/'+$taskCommand+'.exe') ('./cmd/'+$taskCommand);if($LASTEXITCODE -ne 0){throw ('Build failed '+$taskCommand)}}
$taskList=@()
foreach($taskCommand in @('api','dispatcher','worker','consumer')){$taskProcess=Start-Process -FilePath (Join-Path $taskRoot ('bin/'+$taskCommand+'.exe')) -WorkingDirectory $taskRoot -WindowStyle Hidden -RedirectStandardOutput (Join-Path $taskRoot ('data/logs/'+$taskCommand+'.log')) -RedirectStandardError (Join-Path $taskRoot ('data/logs/'+$taskCommand+'.err.log')) -PassThru;$taskList+=@{name=$taskCommand;id=$taskProcess.Id}}
$taskList | ConvertTo-Json | Set-Content -LiteralPath $taskState -Encoding utf8
Write-Output 'FlowFeed started at http://localhost:8080 ; logs: data/logs'
