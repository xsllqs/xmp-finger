param(
 [ValidateSet('Inspect','SwitchEnvironment','RestoreEnvironment')][string]$Action='Inspect',
 [ValidateSet('Pacific Standard Time','Eastern Standard Time','Central Standard Time','Mountain Standard Time','US Mountain Standard Time','Alaskan Standard Time','Hawaiian Standard Time')][string]$Zone='Pacific Standard Time',
 [string]$ExpectedSid='', [string]$ResultFile='', [string]$StateRoot='', [bool]$SyncClock=$true
)
$Region='US'
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
$WarningPreference='SilentlyContinue'
$root=$PSScriptRoot
$sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$dataRoot=$StateRoot
$state=Join-Path $dataRoot ('state\'+$sid)
$script:notes=New-Object 'System.Collections.Generic.List[string]'
$script:changed=New-Object 'System.Collections.Generic.List[string]'
$script:failures=New-Object 'System.Collections.Generic.List[string]'

function Save-Json($path,$value) {
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($path)) | Out-Null
    $text=ConvertTo-Json -InputObject $value -Depth 30
    [IO.File]::WriteAllText($path+'.tmp',$text,(New-Object Text.UTF8Encoding($false)))
    Move-Item -LiteralPath ($path+'.tmp') -Destination $path -Force
}
function Load-Json($path) {
    if(Test-Path -LiteralPath $path) {
        $decoded=Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
        foreach($item in $decoded){$item}
    }
}
function StatePath($name) { Join-Path $state ($name+'.json') }
function Is-Admin { ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) }
function Snapshot-Slot([string]$path,[string]$name) {
    $exists=$false; $kind='String'; $value=$null
    if(Test-Path -LiteralPath $path) {
        $key=Get-Item -LiteralPath $path
        if($key.GetValueNames() -contains $name) { $exists=$true; $kind=$key.GetValueKind($name).ToString(); $value=$key.GetValue($name,$null,[Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) }
    }
    [pscustomobject]@{Path=$path;Name=$name;Exists=$exists;Kind=$kind;Value=$value}
}
function Same-Slot($one,$two) {
    if($one.Exists -ne $two.Exists -or $one.Kind -ne $two.Kind) { return $false }
    (ConvertTo-Json -InputObject $one.Value -Compress -Depth 10) -ceq (ConvertTo-Json -InputObject $two.Value -Compress -Depth 10)
}
function Write-Slot($slot) {
    if(-not $slot.Exists) { if(Test-Path -LiteralPath $slot.Path){Remove-ItemProperty -LiteralPath $slot.Path -Name $slot.Name -ErrorAction SilentlyContinue}; return }
    if(-not (Test-Path -LiteralPath $slot.Path)){New-Item -Path $slot.Path -Force | Out-Null}
    $kind=[Enum]::Parse([Microsoft.Win32.RegistryValueKind],[string]$slot.Kind)
    $value=$slot.Value
    switch([string]$slot.Kind) { 'DWord' {$value=[int]$value}; 'QWord' {$value=[long]$value}; 'MultiString' {$value=[string[]]@($value)}; 'Binary' {$value=[byte[]]@($value)} }
    $hive=if($slot.Path.StartsWith('HKCU:\')){[Microsoft.Win32.Registry]::CurrentUser}elseif($slot.Path.StartsWith('HKLM:\')){[Microsoft.Win32.Registry]::LocalMachine}else{throw 'Unsupported registry hive'}
    $key=$hive.OpenSubKey($slot.Path.Substring(6),$true)
    try {$key.SetValue([string]$slot.Name,$value,$kind)}finally{$key.Dispose()}
}
function Set-TrackedSlot($file,[string]$path,[string]$name,$value,[string]$kind='String') {
    $list=@(Load-Json $file | Where-Object {$null -ne $_})
    $entry=$list | Where-Object {$_.Original.Path -eq $path -and $_.Original.Name -eq $name} | Select-Object -First 1
    $current=Snapshot-Slot $path $name
    if(-not $entry) {
        $entry=[pscustomobject]@{Original=$current;Applied=$current}
        $list+=@($entry)
    } elseif(-not (Same-Slot $current $entry.Applied)) { throw ('Setting changed by another application: '+$path+' / '+$name) }
    $entry.Applied=[pscustomobject]@{Path=$path;Name=$name;Exists=$true;Kind=$kind;Value=$value}
    Save-Json $file @($list) # Persist the original and intended state before writing.
    Write-Slot $entry.Applied
    if(-not (Same-Slot (Snapshot-Slot $path $name) $entry.Applied)){throw ('Registry verification failed: '+$name)}
}
function Restore-Slots($file) {
    $entries=@(Load-Json $file | Where-Object {$null -ne $_}); $left=@()
    foreach($entry in $entries) {
        try {
            $now=Snapshot-Slot $entry.Original.Path $entry.Original.Name
            if((Same-Slot $now $entry.Original)) { continue }
            if(-not (Same-Slot $now $entry.Applied)){throw ('Changed by another application; original backup retained: '+$entry.Original.Name)}
            Write-Slot $entry.Original
            if(-not (Same-Slot (Snapshot-Slot $entry.Original.Path $entry.Original.Name) $entry.Original)){throw 'Restore verification failed'}
            $script:changed.Add('Restored registry setting: '+$entry.Original.Name)
        } catch { $left+=@($entry); $script:failures.Add($_.Exception.Message) }
    }
    if($left.Count){Save-Json $file @($left)}elseif(Test-Path -LiteralPath $file){Remove-Item -LiteralPath $file}
}
function Policy-Paths {
    @(
        [pscustomobject]@{Name='Chrome';Path='SOFTWARE\Policies\Google\Chrome';Guard='WebRtcIPHandling';Lang='ForcedLanguages';IsList=$true},
        [pscustomobject]@{Name='Edge';Path='SOFTWARE\Policies\Microsoft\Edge';Guard='WebRtcLocalhostIpHandling';Lang='DefinePreferredLanguages';IsList=$false}
    )
}
function Read-Value($path,$name) { $v=Snapshot-Slot $path $name; if($v.Exists){return $v.Value}; return $null }
function Get-Target([string]$region) {
    switch($region) {
        'US' {@{Language='en-US';GeoId=244;Zone=$Zone;Browser=@('en-US','en')}}
        'JP' {@{Language='ja-JP';GeoId=122;Zone='Tokyo Standard Time';Browser=@('ja','en-US','zh-CN')}}
        'TW' {@{Language='zh-TW';GeoId=237;Zone='Taipei Standard Time';Browser=@('zh-TW','zh','en-US','en')}}
    }
}
function Set-BrowserLanguage($target) {
    $file=StatePath 'environment-policies'
    # Restore our previous list before writing another region (different list lengths).
    if(Test-Path -LiteralPath $file){Restore-Slots $file}
    foreach($browser in Policy-Paths) {
        try {
            $path='HKLM:\'+$browser.Path
            if($browser.IsList) {
                $path+='\'+$browser.Lang
                $userPath='HKCU:\'+$browser.Path+'\'+$browser.Lang
                if((Test-Path -LiteralPath $userPath) -and @((Get-Item -LiteralPath $userPath).GetValueNames()).Count){$script:notes.Add($browser.Name+' current-user language policy left unchanged');continue}
                $existing=@(); if(Test-Path -LiteralPath $path){$existing=@((Get-Item -LiteralPath $path).GetValueNames())}
                # Do not erase enterprise/other application language lists.
                $tracked=@(Load-Json $file | Where-Object {$_.Original.Path -eq $path})
                if($existing.Count -and -not $tracked.Count) { $script:notes.Add($browser.Name+' existing language policy left unchanged'); continue }
                if($tracked.Count -and $existing.Count -gt $target.Browser.Count) { $script:notes.Add($browser.Name+' language policy count changed; restore before changing region'); continue }
                for($i=0;$i -lt $target.Browser.Count;$i++){Set-TrackedSlot $file $path ([string]($i+1)) ([string]$target.Browser[$i])}
            } else {
                if(Read-Value ('HKCU:\'+$browser.Path) $browser.Lang){$script:notes.Add($browser.Name+' current-user language policy left unchanged');continue}
                $existing=Read-Value $path $browser.Lang
                $tracked=@(Load-Json $file | Where-Object {$_.Original.Path -eq $path -and $_.Original.Name -eq $browser.Lang})
                if($existing -and -not $tracked.Count) { $script:notes.Add($browser.Name+' existing language policy left unchanged'); continue }
                Set-TrackedSlot $file $path $browser.Lang ($target.Browser -join ',')
            }
            $script:changed.Add($browser.Name+' preferred language policy updated; restart browser')
        }catch{$script:failures.Add($_.Exception.Message)}
    }
}
function WebRtc-PolicyPaths {
    @(Policy-Paths) + @([pscustomobject]@{Name='Chromium';Path='SOFTWARE\Policies\Chromium';Guard='WebRtcIPHandling'})
}
function Enable-WebRtc {
    $file=StatePath 'webrtc'
    foreach($browser in WebRtc-PolicyPaths) {
        try {
            $path='HKLM:\'+$browser.Path; $value='disable_non_proxied_udp'
            $machine=Read-Value $path $browser.Guard
            $user=Read-Value ('HKCU:\'+$browser.Path) $browser.Guard
            $tracked=@(Load-Json $file | Where-Object {$_.Original.Path -eq $path -and $_.Original.Name -eq $browser.Guard})
            if(($machine -and $machine -ne $value -and -not $tracked.Count) -or ($user -and $user -ne $value)) {
                $script:failures.Add($browser.Name+' has another WebRTC policy; left unchanged'); continue
            }
            Set-TrackedSlot $file $path $browser.Guard $value
            $script:changed.Add($browser.Name+' WebRTC policy enabled; restart browser')
        }catch{$script:failures.Add($_.Exception.Message)}
    }
    Save-Json (StatePath 'webrtc-launch') @{Enabled=$true}
    $script:changed.Add('Ant-Browser WebRTC non-proxied UDP protection enabled; restart browser instances')
}
function Disable-Ipv6 {
    $file=StatePath 'ipv6'; $saved=@(Load-Json $file | Where-Object {$null -ne $_})
    $adapters=@(Get-NetAdapter -Physical | Where-Object {$_.Status -eq 'Up'})
    foreach($adapter in $adapters) {
        try {
            $binding=Get-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6
            if(-not $binding.Enabled){continue}
            if(-not @($saved | Where-Object {$_.Guid -eq [string]$adapter.InterfaceGuid}).Count){
                $saved+=@([pscustomobject]@{Guid=[string]$adapter.InterfaceGuid;Name=$adapter.Name;Enabled=[bool]$binding.Enabled})
                Save-Json $file @($saved)
            }
            Disable-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6 -Confirm:$false | Out-Null
            if((Get-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6).Enabled){throw ('IPv6 disable verification failed: '+$adapter.Name)}
            $script:changed.Add('IPv6 disabled on '+$adapter.Name)
        }catch{$script:failures.Add($_.Exception.Message)}
    }
    if(-not $adapters.Count){$script:failures.Add('No active physical network adapters; IPv6 bindings were not changed')}
}
function Restore-Ipv6 {
    $file=StatePath 'ipv6'; $saved=@(Load-Json $file | Where-Object {$null -ne $_}); $left=@()
    foreach($item in $saved) {
        try {
            $adapter=Get-NetAdapter -IncludeHidden | Where-Object {[string]$_.InterfaceGuid -eq $item.Guid} | Select-Object -First 1
            if(-not $adapter){throw ('Adapter not found; backup retained: '+$item.Name)}
            Set-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6 -Enabled ([bool]$item.Enabled) -Confirm:$false | Out-Null
            if([bool](Get-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6).Enabled -ne [bool]$item.Enabled){throw ('IPv6 restore verification failed: '+$item.Name)}
            $script:changed.Add('Original IPv6 binding restored: '+$adapter.Name)
        }catch{$left+=@($item);$script:failures.Add($_.Exception.Message)}
    }
    if($left.Count){Save-Json $file @($left)}elseif(Test-Path -LiteralPath $file){Remove-Item -LiteralPath $file}
}

function Enable-EnvironmentProtections {
    Enable-WebRtc
    Disable-Ipv6
}
function Restore-EnvironmentProtections {
    Restore-Slots (StatePath 'webrtc')
    $marker=StatePath 'webrtc-launch'
    if(Test-Path -LiteralPath $marker){Remove-Item -LiteralPath $marker}
    Restore-Ipv6
}
function Write-ProgressStage([string]$stage) {
    if($ResultFile){Save-Json (Join-Path (Split-Path -Parent $ResultFile) 'progress.json') @{Stage=$stage}}
}
function Inspect-Environment {
    Write-ProgressStage '读取当前系统环境' 
    $policies=@(foreach($browser in WebRtc-PolicyPaths){
        [pscustomobject]@{Name=$browser.Name;Machine=(Read-Value ('HKLM:\'+$browser.Path) $browser.Guard);User=(Read-Value ('HKCU:\'+$browser.Path) $browser.Guard)}
    })
    $adapters=@()
    try {
        foreach($adapter in @(Get-NetAdapter -Physical | Where-Object {$_.Status -eq 'Up'})){
            $binding=Get-NetAdapterBinding -Name $adapter.Name -ComponentID ms_tcpip6
            $adapters+=@([pscustomobject]@{Name=$adapter.Name;Ipv6Enabled=[bool]$binding.Enabled})
        }
    }catch{$script:notes.Add('IPv6 status unavailable: '+$_.Exception.Message)}
    $canRestore=@('environment','environment-policies','timezone-service','timezone-running','webrtc','webrtc-launch','ipv6' | Where-Object {Test-Path -LiteralPath (StatePath $_)}).Count -gt 0
    $marker=Load-Json (StatePath 'webrtc-launch')
    [pscustomobject]@{TimeZone=(Get-TimeZone).Id;LocalTime=(Get-Date).ToString('yyyy-MM-dd HH:mm:ss zzz');Languages=@((Get-WinUserLanguageList).LanguageTag);GeoId=[int](Get-WinHomeLocation).GeoId;Culture=(Get-Culture).Name;CanRestore=$canRestore;WebRtcLaunchEnabled=[bool]$marker.Enabled;WebRtcPolicies=$policies;Ipv6Adapters=$adapters}
}

function Switch-Environment {
    Write-ProgressStage '备份并设置语言和地区'
    $target=Get-Target $Region; $file=StatePath 'environment'
    $original=Load-Json $file
    if(-not $original) {
        $override=Get-WinUILanguageOverride
        $list=@(Get-WinUserLanguageList | ForEach-Object {[pscustomobject]@{Tag=$_.LanguageTag;Tips=@($_.InputMethodTips);Spellchecking=$_.Spellchecking;Handwriting=$_.Handwriting}})
        $original=[pscustomobject]@{LanguageList=$list;GeoId=[int](Get-WinHomeLocation).GeoId;Zone=(Get-TimeZone).Id;UiOverride=if($override){$override.Name}else{''};Culture=(Get-Culture).Name;Completed=@()}
        Save-Json $file $original
    }
    # Original snapshot is kept unchanged across repeated switches.
    try {
        $list=Get-WinUserLanguageList
        $hit=$list | Where-Object {$_.LanguageTag -eq $target.Language} | Select-Object -First 1
        if($hit){[void]$list.Remove($hit)}else{$hit=(New-WinUserLanguageList $target.Language)[0]}
        $list.Insert(0,$hit)
        if(-not (Get-WinUILanguageOverride)){Set-WinUILanguageOverride -Language ([Globalization.CultureInfo]::CurrentUICulture.Name)}
        Set-WinUserLanguageList $list -Force
        Set-WinHomeLocation -GeoId $target.GeoId
        Set-Culture en-US
        $script:changed.Add('Preferred language and region updated; sign out/in may be required')
    }catch{$script:failures.Add($_.Exception.Message)}
    try {
        Write-ProgressStage '设置美国时区'
        $zoneFile=StatePath 'timezone-service'
        $zoneService=Get-Service tzautoupdate -ErrorAction SilentlyContinue
        $serviceFile=StatePath 'timezone-running'
        $zonePath='HKLM:\SYSTEM\CurrentControlSet\Services\tzautoupdate'
        if($zoneService){
        if(-not (Test-Path -LiteralPath $serviceFile)){
            Save-Json $serviceFile @{WasRunning=($zoneService -and $zoneService.Status -eq 'Running');StartValue=(Read-Value $zonePath 'Start');Delayed=(Snapshot-Slot $zonePath 'DelayedAutoStart')}
        }
        Set-TrackedSlot $zoneFile $zonePath 'Start' 4 'DWord'
        Set-Service -Name tzautoupdate -StartupType Disabled
        if($zoneService.Status -eq 'Running'){$zoneService.Stop();$zoneService.WaitForStatus('Stopped',[TimeSpan]::FromSeconds(10))}
        }else{$script:notes.Add('Automatic time zone service is absent; applying selected time zone directly')}
        Set-TimeZone -Id $target.Zone
        if((Get-TimeZone).Id -ne $target.Zone){throw 'Time zone verification failed'}
        $script:changed.Add('Time zone set to '+$target.Zone)
    }catch{$script:failures.Add($_.Exception.Message)}
    Set-BrowserLanguage $target
    Write-ProgressStage '设置 WebRTC 和 IPv6 防护'
    Enable-EnvironmentProtections
}
function Restore-Environment {
    Restore-EnvironmentProtections
    $file=StatePath 'environment'; $original=Load-Json $file
    if($original) {
        try {
            $list=New-WinUserLanguageList ([string]$original.LanguageList[0].Tag)
            $list.Clear()
            foreach($item in $original.LanguageList) {
                $language=(New-WinUserLanguageList ([string]$item.Tag))[0]
                $language.InputMethodTips.Clear(); foreach($tip in @($item.Tips)){ $language.InputMethodTips.Add([string]$tip) }
                $language.Spellchecking=[bool]$item.Spellchecking; $language.Handwriting=[bool]$item.Handwriting
                $list.Add($language)
            }
            Set-WinUserLanguageList $list -Force
            if($original.UiOverride){Set-WinUILanguageOverride -Language $original.UiOverride}else{Set-WinUILanguageOverride}
            Set-WinHomeLocation -GeoId ([int]$original.GeoId)
            if($original.Culture){Set-Culture $original.Culture}
            Set-TimeZone -Id $original.Zone
            $script:changed.Add('Original language, region and time zone restored; sign out/in may be required')
            Remove-Item -LiteralPath $file
        }catch{$script:failures.Add($_.Exception.Message)}
    } else { $script:notes.Add('No environment snapshot from this tool') }
    Restore-Slots (StatePath 'environment-policies')
    Restore-Slots (StatePath 'timezone-service')
    $serviceFile=StatePath 'timezone-running'; $running=Load-Json $serviceFile
    if($running -and -not (Test-Path -LiteralPath (StatePath 'timezone-service'))) {
        try {
            $mode=switch([int]$running.StartValue){2{'Automatic'};3{'Manual'};4{'Disabled'};default{throw 'Unrecognized original time zone service startup type'}}
            Set-Service -Name tzautoupdate -StartupType $mode
            if($running.Delayed){Write-Slot $running.Delayed}
            if($running.WasRunning){Start-Service tzautoupdate}
            Remove-Item -LiteralPath $serviceFile
        }catch{$script:failures.Add($_.Exception.Message)}
    }
}

$result=$null
try {
 if($ExpectedSid -and $sid -ne $ExpectedSid){throw 'UAC used a different Windows account; no settings changed'}
 if($Action -ne 'Inspect' -and -not (Is-Admin)){throw 'Administrator permission required'}
 switch($Action){
  'Inspect' {$result=Inspect-Environment}
  'SwitchEnvironment' {
   Switch-Environment
   if($SyncClock){try{
    $svc=Get-Service W32Time
    if($svc.StartType -eq 'Disabled'){throw 'Windows Time service is disabled; enable it to synchronize time'}
    if($svc.Status -ne 'Running'){$svc.Start();$svc.WaitForStatus('Running',[TimeSpan]::FromSeconds(10))}
    Write-ProgressStage '校准 Windows 时间（最多等待 15 秒）'
    $clock=New-Object Diagnostics.Process
    $clock.StartInfo=New-Object Diagnostics.ProcessStartInfo
    $clock.StartInfo.FileName="$env:SystemRoot\System32\w32tm.exe"
    $clock.StartInfo.Arguments='/resync /rediscover'
    $clock.StartInfo.UseShellExecute=$false
    $clock.StartInfo.CreateNoWindow=$true
    try {
     [void]$clock.Start()
     if(-not $clock.WaitForExit(15000)){$clock.Kill();throw 'Time synchronization timed out after 15 seconds'}
     if($clock.ExitCode -ne 0){throw ('w32tm failed with exit code '+$clock.ExitCode)}
    }finally{$clock.Dispose()}
    $script:changed.Add('Windows clock synchronized; local time follows selected US time zone')
   }catch{$script:failures.Add('Time synchronization: '+$_.Exception.Message)}}
  }
  'RestoreEnvironment' {Restore-Environment}
 }
}catch{$script:failures.Add($_.Exception.Message)}
$output=[pscustomobject]@{Ok=($script:failures.Count -eq 0);Changed=@($script:changed.ToArray());Notes=@($script:notes.ToArray());Errors=@($script:failures.ToArray());Data=$result}
if($ResultFile){Save-Json $ResultFile $output}else{$output | ConvertTo-Json -Depth 30}
