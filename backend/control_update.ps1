param([Parameter(Mandatory=$true)][string]$PlanPath,[int]$TargetPid,[switch]$NoRelaunch,[switch]$NoProgress)
$ErrorActionPreference='Stop'
$plan=Get-Content -LiteralPath $PlanPath -Raw -Encoding UTF8 | ConvertFrom-Json
$logPath=Join-Path (Split-Path -Parent $PlanPath) 'install-waiter.log'
function Write-Log([string]$Message){"[$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss')] $Message" | Out-File -LiteralPath $logPath -Append -Encoding utf8}
trap {
 $message=$_.Exception.Message
 try{Write-Log $message;@{ok=$false;message=$message;backup=$plan.backup}|ConvertTo-Json|Set-Content -LiteralPath $plan.result -Encoding UTF8}catch{}
 if($form){$form.Close();$form.Dispose()}
 exit 1
}
function File-SHA256([string]$Path){
 $stream=[IO.File]::OpenRead($Path);$hash=[Security.Cryptography.SHA256]::Create()
 try{return ([BitConverter]::ToString($hash.ComputeHash($stream))).Replace('-','').ToLowerInvariant()}finally{$hash.Dispose();$stream.Dispose()}
}
function Child-Path([string]$Root,[string]$Relative){
 $resolvedRoot=[IO.Path]::GetFullPath($Root).TrimEnd('\')
 $target=[IO.Path]::GetFullPath((Join-Path $resolvedRoot $Relative))
 if(-not $target.StartsWith($resolvedRoot+'\',[StringComparison]::OrdinalIgnoreCase)){throw 'Update path escapes its root'}
 $part=$target
 while($part -and $part.Length -ge $resolvedRoot.Length){
  if(Test-Path -LiteralPath $part){if((Get-Item -LiteralPath $part -Force).Attributes -band [IO.FileAttributes]::ReparsePoint){throw 'Update path contains a junction or symbolic link'}}
  $part=Split-Path -Parent $part
 }
 return $target
}
function Copy-Retry([string]$Source,[string]$Destination){
 for($attempt=0;$attempt -lt 20;$attempt++){
  try{Copy-Item -LiteralPath $Source -Destination $Destination -Force -ErrorAction Stop;return}catch{if($attempt -eq 19){throw};Start-Sleep -Milliseconds 500}
 }
}
$form=$null;$progressBar=$null;$progressText=$null
function Set-InstallProgress([int]$percent,[string]$message){
 if($form){$progressBar.Value=[Math]::Max(0,[Math]::Min(100,$percent));$progressText.Text=([string]$percent+'% · '+$message);$form.Refresh();[Windows.Forms.Application]::DoEvents()}
}
if(-not $NoProgress){
 Add-Type -AssemblyName System.Windows.Forms
 Add-Type -AssemblyName System.Drawing
 $form=New-Object Windows.Forms.Form
 $form.Text='Ant-Browser 更新安装';$form.ClientSize=New-Object Drawing.Size(460,120)
 $form.StartPosition='CenterScreen';$form.FormBorderStyle='FixedDialog';$form.ControlBox=$false
 $progressText=New-Object Windows.Forms.Label
 $progressText.Location=New-Object Drawing.Point(20,20);$progressText.Size=New-Object Drawing.Size(420,35)
 $progressBar=New-Object Windows.Forms.ProgressBar
 $progressBar.Location=New-Object Drawing.Point(20,65);$progressBar.Size=New-Object Drawing.Size(420,24)
 $form.Controls.Add($progressText);$form.Controls.Add($progressBar)
 $form.Show();Set-InstallProgress 0 '正在结束客户端，准备安装…'
}
# Hold a handle to the exact original process. Never kill by image name or
# recurse through its children: the detached installer is itself a child.
$target=$null
if($TargetPid -gt 0){
 $target=Get-Process -Id $TargetPid -ErrorAction SilentlyContinue
 if($target){
  $expected=[IO.Path]::GetFullPath((Join-Path $plan.root $plan.executable))
  if(-not [string]::Equals($target.MainModule.FileName,$expected,[StringComparison]::OrdinalIgnoreCase)){throw 'Update target process does not match the installation executable'}
  [void]$target.Handle
 }
}
Write-Log 'waiter started: managed portable update'
if($target){
 # Allow the readiness acknowledgement to reach the UI; no exit confirmation
 # or frontend Quit callback is required for installation to proceed.
 $deadline=(Get-Date).AddSeconds(2)
 while(-not $target.HasExited -and (Get-Date) -lt $deadline){Set-InstallProgress 0 '正在结束客户端，准备安装…';Start-Sleep -Milliseconds 100}
 if(-not $target.HasExited){Write-Log 'force stopping verified client process';$target.Kill()}
 if(-not $target.WaitForExit(15000)){throw 'Client process did not terminate within 15 seconds'}
 $target.Dispose()
}
# End only runtime executables that this verified manifest replaces inside
# this installation. This releases Chromium and proxy DLL/file locks without
# touching browsers or proxies belonging to another installation.
Set-InstallProgress 2 '正在结束本客户端目录内的浏览器和代理内核…'
$runtimePaths=@{}
foreach($entry in $plan.files){
 if($entry.path -match '^(chrome/bundled/|bin/).+\.exe$'){
  $runtimePaths[(Child-Path $plan.root $entry.path).ToLowerInvariant()]=$true
 }
}
$runtimeProcesses=@(Get-Process | Where-Object {
 try{$path=$_.Path;if($path -and $runtimePaths.ContainsKey($path.ToLowerInvariant())){[void]$_.Handle;$true}else{$false}}catch{$false}
})
foreach($runtimeProcess in $runtimeProcesses){
 try{if(-not $runtimeProcess.HasExited){$runtimeProcess.Kill()};if(-not $runtimeProcess.WaitForExit(15000)){throw 'Runtime process failed to stop'}}finally{$runtimeProcess.Dispose()}
}
$prepared=@();$changed=@();$ok=$false
try{
 $total=@($plan.files).Count;$index=0
 foreach($entry in $plan.files){
  Set-InstallProgress ([int](5+25*$index/[Math]::Max(1,$total))) '正在校验文件并备份旧版本…'
  $index++
  $relative=$entry.path
  $destinationRelative=if($relative -eq 'Ant-Browser-Local.exe'){$plan.executable}else{$relative}
  $source=Child-Path $plan.stage $relative
  $target=Child-Path $plan.root $destinationRelative
  $backup=Child-Path $plan.backup $destinationRelative
  if((File-SHA256 $source) -ne $entry.sha256){throw "Staged file checksum mismatch: $relative"}
  $existed=Test-Path -LiteralPath $target -PathType Leaf
  if(Test-Path -LiteralPath $target -PathType Container){throw "Target is a directory: $relative"}
  if($existed){New-Item -ItemType Directory -Path (Split-Path -Parent $backup) -Force | Out-Null;Copy-Retry $target $backup}
  $prepared+=@{source=$source;target=$target;backup=$backup;existed=$existed;hash=$entry.sha256}
 }
 $index=0
 foreach($file in $prepared){
  Set-InstallProgress ([int](30+65*$index/[Math]::Max(1,$total))) ('正在安装：'+[IO.Path]::GetFileName($file.target))
  $index++
  New-Item -ItemType Directory -Path (Split-Path -Parent $file.target) -Force | Out-Null
  $changed+=,$file
  Copy-Retry $file.source $file.target
  if((File-SHA256 $file.target) -ne $file.hash){throw 'Installed file checksum mismatch'}
 }
 if(Test-Path -LiteralPath $plan.pending){Remove-Item -LiteralPath $plan.pending -Force}
 @{ok=$true;message='更新安装成功';backup=$plan.backup} | ConvertTo-Json | Set-Content -LiteralPath $plan.result -Encoding UTF8
 Set-InstallProgress 100 '安装完成，正在启动新版本…'
 $ok=$true;Write-Log 'portable update installed and verified'
}catch{
 Set-InstallProgress 0 '安装失败，正在恢复旧版本…'
 $failure=$_.Exception.Message;Write-Log $failure
 $rollbackFailure=@()
 foreach($file in $changed){
  try{if($file.existed){Copy-Retry $file.backup $file.target}else{if(Test-Path -LiteralPath $file.target){Remove-Item -LiteralPath $file.target -Force}}}catch{$rollbackFailure+=$_.Exception.Message}
 }
 @{ok=$false;message=$failure;rollbackErrors=$rollbackFailure;backup=$plan.backup} | ConvertTo-Json | Set-Content -LiteralPath $plan.result -Encoding UTF8
}
if(-not $NoRelaunch){
 $executable=Child-Path $plan.root $plan.executable
 try{Start-Process -FilePath $executable -WorkingDirectory $plan.root}catch{Write-Log $_.Exception.Message}
}
if($form){$form.Close();$form.Dispose()}
if(-not $ok){exit 1}
