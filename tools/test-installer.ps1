# Tests the MSI lifecycle on a disposable Windows host: upgrade from the
# previous release, repair, uninstall, a fresh install, the settings that
# later runs without properties keep, repairs as a standard user, an install
# in a folder with special characters, and an install with a virtual service
# account. An independent windows_exporter.exe from another directory must
# survive every operation of the new package. Run it only on a throwaway
# machine such as a CI runner: it installs and removes the windows_exporter
# service.

[CmdletBinding()]
Param (
    # MSI built by this pipeline.
    [Parameter(Mandatory = $true)]
    [String] $Msi,
    # MSI used for the upgrade. Its version must be higher than the previous
    # release. Defaults to $Msi.
    [Parameter(Mandatory = $false)]
    [String] $UpgradeMsi = '',
    # MSI with a higher version than $Msi, for the major upgrade that must keep
    # the remembered settings. Defaults to $UpgradeMsi.
    [Parameter(Mandatory = $false)]
    [String] $HigherMsi = '',
    # Executable packaged in $Msi and $UpgradeMsi.
    [Parameter(Mandatory = $true)]
    [String] $Executable,
    # Release to upgrade from, for example 0.32.0-beta.1. Packages up to 0.31.x
    # stop every windows_exporter.exe with taskkill /T, which also ends
    # unrelated processes whose stale parent process ID matches, like the
    # runner agent of a CI job.
    [Parameter(Mandatory = $true)]
    [String] $PreviousVersion,
    [Parameter(Mandatory = $false)]
    [String] $WorkDir = $(if ($env:RUNNER_TEMP) { Join-Path $env:RUNNER_TEMP 'installer-test' } else { Join-Path $env:TEMP 'installer-test' })
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3

if (-not $UpgradeMsi) { $UpgradeMsi = $Msi }
if (-not $HigherMsi) { $HigherMsi = $UpgradeMsi }

$Msi = (Resolve-Path $Msi).Path
$UpgradeMsi = (Resolve-Path $UpgradeMsi).Path
$HigherMsi = (Resolve-Path $HigherMsi).Path
$Executable = (Resolve-Path $Executable).Path

$serviceName = 'windows_exporter'
$servicePort = 9182
$foreignPort = 19182
$lingeringPort = 19183
$installDir = Join-Path $env:ProgramFiles 'windows_exporter'
$installedExe = Join-Path $installDir 'windows_exporter.exe'
$configFile = Join-Path $installDir 'config.yaml'
$settingsKey = 'HKLM:\SOFTWARE\prometheus-community\windows_exporter'

New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null

function Write-Step([String] $Message) {
    Write-Host "::group::$Message"
}

# Some runs lose the runner during the repair or uninstall, and then no log
# is uploaded. Print what Windows Installer and Windows did around each
# operation, so passing runs show what could end or starve the runner.
function Get-RunnerProcess {
    return @(Get-Process -Name 'Runner.Listener', 'Runner.Worker' -ErrorAction SilentlyContinue |
            ForEach-Object { "$($_.Name)=$($_.Id)" }) -join ' '
}

function Write-MsiexecDiagnostic([String] $Log, [DateTime] $Since) {
    if (Test-Path $Log) {
        # The verbose log is UTF-16.
        Select-String -Path $Log -Encoding unicode -Pattern 'RESTART MANAGER', 'reboot', 'in use', 'Return value 3', 'KillProcess' |
            ForEach-Object { Write-Host "  msi: $($_.Line.Trim())" }
    }

    $events = Get-WinEvent -ErrorAction SilentlyContinue -FilterHashtable @{
        LogName   = 'System', 'Application'
        StartTime = $Since
    } | Where-Object {
        $_.Level -le 3 -or $_.ProviderName -in 'Microsoft-Windows-RestartManager', 'Service Control Manager', 'MsiInstaller'
    }

    foreach ($entry in (@($events) | Sort-Object TimeCreated)) {
        $message = ($entry.Message -split "`r?`n")[0]
        Write-Host "  event: $($entry.TimeCreated.ToString('HH:mm:ss.fff')) $($entry.LogName)/$($entry.ProviderName)/$($entry.Id): $message"
    }
}

function Invoke-Msiexec([String] $Name, [String[]] $Arguments, [Switch] $PreviousPackage) {
    $log = Join-Path $WorkDir "$Name.log"
    $allArguments = $Arguments + @('/qn', '/norestart', '/L*v', "`"$log`"")
    Write-Host "msiexec $($allArguments -join ' ')"
    Write-Host "  runner before: $(Get-RunnerProcess)"

    $since = Get-Date
    $process = Start-Process -FilePath 'msiexec.exe' -ArgumentList $allArguments -Wait -PassThru
    Write-Host "  msiexec $Name took $([Math]::Round(((Get-Date) - $since).TotalSeconds, 1)) s, exit code $($process.ExitCode)"
    Write-Host "  runner after: $(Get-RunnerProcess)"
    Write-MsiexecDiagnostic -Log $log -Since $since

    # The package disables the Restart Manager, so no operation may shut down
    # applications that hold its files. An upgrade removes the previous release
    # with the previous package's settings, which still enable it.
    if (-not $PreviousPackage -and (Test-Path $log)) {
        $shutdown = Select-String -Path $log -Encoding unicode -Pattern 'RESTART MANAGER: Successfully shut down'
        if ($null -ne $shutdown) {
            throw "msiexec $Name let the Restart Manager shut down applications, see $log"
        }
    }

    # 3010 means success, but a restart is required.
    if ($process.ExitCode -ne 0 -and $process.ExitCode -ne 3010) {
        throw "msiexec $Name failed with exit code $($process.ExitCode), see $log"
    }
}

# Runs msiexec as SYSTEM through a scheduled task.
function Invoke-MsiexecAsSystem([String] $Name, [String] $Arguments) {
    $log = Join-Path $WorkDir "$Name.log"
    $taskName = "windows_exporter-installer-test-$Name"
    $action = New-ScheduledTaskAction -Execute 'msiexec.exe' -Argument "$Arguments /qn /norestart /L*v `"$log`""
    Write-Host "msiexec $($action.Arguments) (SYSTEM)"
    Register-ScheduledTask -TaskName $taskName -Action $action -User 'SYSTEM' -RunLevel Highest -Force | Out-Null
    try {
        Start-ScheduledTask -TaskName $taskName
        $deadline = (Get-Date).AddSeconds(120)
        do {
            if ((Get-Date) -ge $deadline) {
                throw "msiexec $Name as SYSTEM did not end, see $log"
            }

            Start-Sleep -Seconds 1
            # 0x41301 means that the task is running, 0x41303 that it has not run yet.
            $exitCode = (Get-ScheduledTaskInfo -TaskName $taskName).LastTaskResult
        } while ($exitCode -in 0x41301, 0x41303)
    } finally {
        Unregister-ScheduledTask -TaskName $taskName -Confirm:$false
    }

    if ($exitCode -notin 0, 3010) {
        throw "msiexec $Name as SYSTEM failed with exit code $exitCode, see $log"
    }
}

function Get-ProductCode {
    $codes = @(Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall' |
            Where-Object { $_.GetValue('DisplayName') -eq $serviceName -and $_.GetValue('WindowsInstaller') -eq 1 } |
            ForEach-Object PSChildName)
    if ($codes.Count -ne 1) {
        throw "expected one installed $serviceName package, found '$($codes -join "', '")'"
    }

    return $codes[0]
}

# Creates a local account that is only in the Users group, and a directory for
# its installer logs.
function New-StandardUser([String] $Directory) {
    $name = 'wetest'
    $password = 'Aa1!' + [Guid]::NewGuid().ToString('N').Substring(0, 20)
    & net.exe user $name $password /add /y | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "net user $name failed with exit code $LASTEXITCODE"
    }

    New-Item -ItemType Directory -Force -Path $Directory | Out-Null
    & icacls.exe $Directory /grant "${name}:(OI)(CI)M" | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "icacls $Directory failed with exit code $LASTEXITCODE"
    }

    return [PSCredential]::new("$env:COMPUTERNAME\$name", (ConvertTo-SecureString $password -AsPlainText -Force))
}

function Remove-StandardUser([PSCredential] $Credential) {
    & net.exe user $Credential.GetNetworkCredential().UserName /delete | Out-Null
}

# Windows asks a standard user for administrator credentials before it repairs
# a package that runs elevated custom actions (KB5067315). Exempt this package,
# so that its own check is tested.
$repairPolicyKey = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\Installer'

# Newer updates of Windows 11 24H2 and 25H2 read another name of the list.
# Only one of them may exist. The runner is a Windows Server.
$repairPolicyList = 'SecureRepairWhitelist'

function Enable-StandardUserRepair([String] $ProductCode) {
    New-Item -Force -Path "$repairPolicyKey\$repairPolicyList" | Out-Null
    New-ItemProperty -Force -Path "$repairPolicyKey\$repairPolicyList" -Name $ProductCode -PropertyType String -Value '' | Out-Null
    New-ItemProperty -Force -Path $repairPolicyKey -Name 'SecureRepairPolicy' -PropertyType DWord -Value 2 | Out-Null
}

function Disable-StandardUserRepair {
    Remove-ItemProperty -Path $repairPolicyKey -Name 'SecureRepairPolicy' -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force -Path "$repairPolicyKey\$repairPolicyList" -ErrorAction SilentlyContinue
}

function Invoke-MsiexecAsUser([PSCredential] $Credential, [String] $Directory, [String] $Name, [String] $Arguments) {
    $log = Join-Path $Directory "$Name.log"
    Write-Host "msiexec $Arguments /qn /norestart (standard user)"
    $process = Start-Process -FilePath 'msiexec.exe' -Credential $Credential -WorkingDirectory $Directory -PassThru `
        -ArgumentList "$Arguments /qn /norestart /L*v `"$log`""
    # Keeps the exit code available after the process ended.
    $null = $process.Handle
    if (-not $process.WaitForExit(120000)) {
        Stop-Process -Id $process.Id -Force
        throw "msiexec $Name as a standard user did not end"
    }

    $rejected = $false
    if (Test-Path $log) {
        Copy-Item -Force $log $WorkDir
        $rejected = $null -ne (Select-String -Path $log -Encoding unicode -SimpleMatch 'Only an administrator can change the settings')
    }

    Write-Host "  exit code $($process.ExitCode), rejected by the package: $rejected"
    return [PSCustomObject] @{ ExitCode = $process.ExitCode; Rejected = $rejected }
}

function Wait-HttpOk([Int32] $Port, [String] $Path, [Int32] $TimeoutSeconds = 60) {
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ($true) {
        try {
            $response = Invoke-WebRequest -Uri "http://127.0.0.1:$Port$Path" -UseBasicParsing -TimeoutSec 30
            if ($response.StatusCode -eq 200) {
                return [String] $response.Content
            }
        } catch {
            if ((Get-Date) -ge $deadline) {
                throw "http://127.0.0.1:$Port$Path did not answer within $TimeoutSeconds seconds: $_"
            }
        }

        Start-Sleep -Seconds 1
    }
}

function Assert-ServiceRunning([Int32] $Port = $servicePort) {
    $deadline = (Get-Date).AddSeconds(60)
    while ($true) {
        $service = Get-Service -Name $serviceName -ErrorAction SilentlyContinue
        if ($null -ne $service -and $service.Status -eq 'Running') {
            break
        }

        if ((Get-Date) -ge $deadline) {
            throw "service $serviceName is not running: $(if ($service) { $service.Status } else { 'not installed' })"
        }

        Start-Sleep -Seconds 1
    }

    $metrics = Wait-HttpOk -Port $Port -Path '/metrics'
    if ($metrics -notmatch '(?m)^windows_exporter_build_info\{') {
        throw 'the service scrape has no windows_exporter_build_info metric'
    }

    return $metrics
}

function Assert-ServiceRemoved {
    if ($null -ne (Get-Service -Name $serviceName -ErrorAction SilentlyContinue)) {
        throw "service $serviceName still exists after uninstall"
    }

    if (Test-Path $installedExe) {
        throw "$installedExe still exists after uninstall"
    }
}

function Get-ServiceImagePath {
    return [String] (Get-ItemProperty -Path "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName").ImagePath
}

# Checks that the service command line has every expected flag and none of the
# unexpected ones.
function Assert-ServiceFlags([String] $Operation, [String[]] $Expected, [String[]] $Unexpected = @()) {
    $imagePath = Get-ServiceImagePath
    Write-Host "  ImagePath after $Operation`: $imagePath"
    foreach ($flag in $Expected) {
        if (-not $imagePath.Contains($flag)) {
            throw "the service command line after $Operation has no $flag`: $imagePath"
        }
    }

    foreach ($flag in $Unexpected) {
        if ($imagePath.Contains($flag)) {
            throw "the service command line after $Operation still has $flag`: $imagePath"
        }
    }
}

# Add/Remove Programs shows where the package is installed.
function Assert-InstallLocation {
    $location = @(Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall' |
            ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
            Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq $serviceName } |
            ForEach-Object { $_.PSObject.Properties['InstallLocation'] } | Where-Object { $_ } | ForEach-Object Value)
    if ($location.Count -ne 1 -or $location[0].TrimEnd('\') -ne $installDir) {
        throw "InstallLocation in Add/Remove Programs is '$($location -join "', '")', expected $installDir"
    }
}

# The empty config.yaml of a default install is removed with the rest.
function Assert-InstallDirRemoved {
    if (Test-Path $installDir) {
        throw "$installDir still exists after uninstall: $((Get-ChildItem -Recurse -Force -Name $installDir) -join ', ')"
    }
}

# Adds the account to or removes it from the Performance Monitor Users group.
# The LocalAccounts cmdlets do not load in every PowerShell 7 release, so use
# net.exe with the name that the well-known group has in this language.
function Set-PerformanceMonitorUser([String] $Member, [Switch] $Add) {
    $group = ([Security.Principal.SecurityIdentifier] 'S-1-5-32-558').Translate([Security.Principal.NTAccount]).Value -replace '^.*\\', ''
    & net.exe localgroup $group $Member $(if ($Add) { '/add' } else { '/delete' })
    if ($LASTEXITCODE -ne 0) {
        throw "net localgroup $group $Member failed with exit code $LASTEXITCODE"
    }
}

function Assert-InstalledExecutable {
    $expected = (Get-FileHash -Algorithm SHA256 $Executable).Hash
    $actual = (Get-FileHash -Algorithm SHA256 $installedExe).Hash
    if ($expected -ne $actual) {
        throw "installed executable $installedExe ($actual) is not the packaged executable $Executable ($expected)"
    }
}

# The independent instance runs from another directory, like a second copy of
# the exporter or a HostProcess container on a Kubernetes node.
$foreignExe = Join-Path $WorkDir 'foreign\windows_exporter.exe'
New-Item -ItemType Directory -Force -Path (Split-Path $foreignExe) | Out-Null
Copy-Item -Force $Executable $foreignExe
$script:foreign = $null

function Start-Foreign {
    $script:foreign = Start-Process -FilePath $foreignExe -PassThru `
        -ArgumentList "--web.listen-address=127.0.0.1:$foreignPort", '--collectors.enabled=os' `
        -RedirectStandardOutput (Join-Path $WorkDir 'foreign.stdout.log') `
        -RedirectStandardError (Join-Path $WorkDir 'foreign.stderr.log')
    Wait-HttpOk -Port $foreignPort -Path '/health' | Out-Null
    Write-Host "independent windows_exporter.exe runs as PID $($script:foreign.Id)"
}

function Test-ForeignAlive {
    return ($null -ne $script:foreign) -and -not $script:foreign.HasExited
}

function Assert-ForeignAlive([String] $Operation) {
    if (-not (Test-ForeignAlive)) {
        throw "$Operation stopped the independent windows_exporter.exe (PID $($script:foreign.Id))"
    }

    Wait-HttpOk -Port $foreignPort -Path '/health' -TimeoutSeconds 10 | Out-Null
}

try {
    Write-Step "Install the previous release $PreviousVersion"
    $previousMsi = Join-Path $WorkDir "windows_exporter-$PreviousVersion-amd64.msi"
    $checksums = Join-Path $WorkDir "sha256sums-$PreviousVersion.txt"
    $releaseUrl = "https://github.com/prometheus-community/windows_exporter/releases/download/v$PreviousVersion"
    Invoke-WebRequest -Uri "$releaseUrl/windows_exporter-$PreviousVersion-amd64.msi" -OutFile $previousMsi -UseBasicParsing
    Invoke-WebRequest -Uri "$releaseUrl/sha256sums.txt" -OutFile $checksums -UseBasicParsing

    $expectedHash = ''
    foreach ($line in Get-Content $checksums) {
        if ($line -match "^([0-9a-f]{64})\s+windows_exporter-$([Regex]::Escape($PreviousVersion))-amd64\.msi$") {
            $expectedHash = $Matches[1]
        }
    }

    if (-not $expectedHash) {
        throw "sha256sums.txt of $PreviousVersion has no entry for the amd64 MSI"
    }

    $actualHash = (Get-FileHash -Algorithm SHA256 $previousMsi).Hash.ToLowerInvariant()
    if ($actualHash -ne $expectedHash) {
        throw "checksum mismatch for $previousMsi`: $actualHash, expected $expectedHash"
    }

    Invoke-Msiexec -Name 'install-previous' -Arguments @('/i', "`"$previousMsi`"") -PreviousPackage
    Assert-ServiceRunning | Out-Null
    Write-Host '::endgroup::'

    Write-Step 'Configure the previous release'
    # A configuration that differs from the defaults shows whether the upgrade keeps it.
    Set-Content -Path $configFile -Value "collectors:`n  enabled: os,service`n" -Encoding ascii
    Restart-Service -Name $serviceName
    Assert-ServiceRunning | Out-Null
    Write-Host '::endgroup::'

    Write-Step 'Upgrade to this build'
    Start-Foreign
    Invoke-Msiexec -Name 'upgrade' -Arguments @('/i', "`"$UpgradeMsi`"") -PreviousPackage
    $metrics = Assert-ServiceRunning
    Assert-InstalledExecutable

    if (-not (Test-Path $configFile) -or (Get-Content -Raw $configFile) -notmatch 'enabled: os,service') {
        throw "the upgrade did not keep $configFile"
    }

    if ($metrics -notmatch '(?m)^windows_exporter_collector_success\{collector="os"\} 1' -or
        $metrics -match '(?m)^windows_exporter_collector_success\{collector="cpu"\}') {
        throw 'the upgraded service does not use the kept configuration'
    }

    # The previous package removes itself with its own logic, so it must be
    # 0.32.0-beta.0 or newer to leave the independent instance running.
    Assert-ForeignAlive -Operation 'upgrade'
    Write-Host '::endgroup::'

    Write-Step 'Repair this build'
    Invoke-Msiexec -Name 'repair' -Arguments @('/fa', "`"$UpgradeMsi`"")
    Assert-ServiceRunning | Out-Null
    Assert-InstalledExecutable
    Assert-ForeignAlive -Operation 'repair'
    Write-Host '::endgroup::'

    Write-Step 'Uninstall this build'
    Invoke-Msiexec -Name 'uninstall' -Arguments @('/x', "`"$UpgradeMsi`"")
    Assert-ServiceRemoved
    Assert-ForeignAlive -Operation 'uninstall'

    # The uninstall removes config.yaml only while it is empty; a configuration the user wrote stays.
    if (-not (Test-Path $configFile) -or (Get-Content -Raw $configFile) -notmatch 'enabled: os,service') {
        throw "the uninstall did not keep the configured $configFile"
    }

    Remove-Item -Recurse -Force $installDir
    Write-Host '::endgroup::'

    Write-Step 'Fresh install of this build'
    Invoke-Msiexec -Name 'install' -Arguments @('/i', "`"$Msi`"", "LISTEN_PORT=$servicePort")
    Assert-ServiceRunning | Out-Null
    Assert-InstalledExecutable
    Assert-InstallLocation
    Assert-ForeignAlive -Operation 'install'
    Write-Host '::endgroup::'

    Write-Step 'Uninstall the fresh install'
    Invoke-Msiexec -Name 'uninstall-fresh' -Arguments @('/x', "`"$Msi`"")
    Assert-ServiceRemoved
    Assert-InstallDirRemoved
    Assert-ForeignAlive -Operation 'uninstall of the fresh install'
    Write-Host '::endgroup::'

    Write-Step 'Install this build with settings'
    # Each install remembers its settings, so later runs without the
    # properties keep them instead of falling back to the defaults.
    $settingsPort = 9183
    $settingsFlags = @("--web.listen-address=`":$settingsPort`"", '--collectors.enabled os,service', '--log.level=debug')
    Invoke-Msiexec -Name 'install-settings' -Arguments @('/i', "`"$Msi`"", "LISTEN_PORT=$settingsPort", 'ENABLED_COLLECTORS=os,service', 'EXTRA_FLAGS="--log.level=debug"')
    Assert-ServiceRunning -Port $settingsPort | Out-Null
    Assert-ServiceFlags -Operation 'the install with settings' -Expected $settingsFlags
    $remembered = Get-ItemProperty -Path $settingsKey
    if ($remembered.LISTEN_PORT -ne "$settingsPort" -or $remembered.APPLICATIONFOLDER.TrimEnd('\') -ne $installDir) {
        throw "$settingsKey does not hold the settings of the install: LISTEN_PORT=$($remembered.LISTEN_PORT), APPLICATIONFOLDER=$($remembered.APPLICATIONFOLDER)"
    }
    Assert-ForeignAlive -Operation 'install with settings'
    Write-Host '::endgroup::'

    Write-Step 'Run this build again without settings'
    Invoke-Msiexec -Name 'rerun-settings' -Arguments @('/i', "`"$Msi`"")
    Assert-ServiceRunning -Port $settingsPort | Out-Null
    Assert-ServiceFlags -Operation 'the run without settings' -Expected $settingsFlags
    Write-Host '::endgroup::'

    Write-Step 'Repair this build without settings'
    Invoke-Msiexec -Name 'repair-settings' -Arguments @('/fa', "`"$Msi`"")
    Assert-ServiceRunning -Port $settingsPort | Out-Null
    Assert-ServiceFlags -Operation 'the repair' -Expected $settingsFlags
    Write-Host '::endgroup::'

    # A major upgrade removes the service of $Msi and creates it again.
    Write-Step 'Upgrade without settings'
    Invoke-Msiexec -Name 'upgrade-settings' -Arguments @('/i', "`"$HigherMsi`"")
    if ($HigherMsi -ne $Msi -and $null -eq (Select-String -Path (Join-Path $WorkDir 'upgrade-settings.log') -Encoding unicode -Pattern 'Property\(S\): (WIX_UPGRADE_DETECTED|OLDERVERSIONBEINGUPGRADED) = ')) {
        throw "the run of $HigherMsi was not a major upgrade"
    }

    Assert-ServiceRunning -Port $settingsPort | Out-Null
    Assert-ServiceFlags -Operation 'the upgrade without settings' -Expected $settingsFlags
    Assert-ForeignAlive -Operation 'upgrade without settings'
    Write-Host '::endgroup::'

    Write-Step 'Change one setting'
    # A property on the command line replaces its remembered value only.
    $changedPort = 9184
    Invoke-Msiexec -Name 'change-settings' -Arguments @('/i', "`"$HigherMsi`"", "LISTEN_PORT=$changedPort")
    Assert-ServiceRunning -Port $changedPort | Out-Null
    Assert-ServiceFlags -Operation 'the change of the port' `
        -Expected @("--web.listen-address=`":$changedPort`"", '--collectors.enabled os,service', '--log.level=debug') `
        -Unexpected @(":$settingsPort")
    Write-Host '::endgroup::'

    Write-Step 'Change a setting as SYSTEM'
    # Software deployment tools run the installer as SYSTEM.
    $systemPort = 9185
    Invoke-MsiexecAsSystem -Name 'change-system' -Arguments "/i `"$HigherMsi`" LISTEN_PORT=$systemPort"
    Assert-ServiceRunning -Port $systemPort | Out-Null
    Assert-ServiceFlags -Operation 'the change as SYSTEM' `
        -Expected @("--web.listen-address=`":$systemPort`"", '--collectors.enabled os,service', '--log.level=debug')
    Write-Host '::endgroup::'

    Write-Step 'Repair as a standard user'
    # A standard user may repair the package, but not change its settings.
    $productCode = Get-ProductCode
    $repairFlags = @("--web.listen-address=`":$systemPort`"", '--collectors.enabled os,service', '--log.level=debug')
    $userDir = Join-Path $env:PUBLIC 'windows_exporter-installer-test'
    $credential = New-StandardUser -Directory $userDir
    try {
        Enable-StandardUserRepair -ProductCode $productCode
        $result = Invoke-MsiexecAsUser -Credential $credential -Directory $userDir -Name 'repair-user' -Arguments "/fa $productCode"
        if ($result.ExitCode -notin 0, 3010) {
            throw "the repair by a standard user failed with exit code $($result.ExitCode)"
        }

        Assert-ServiceRunning -Port $systemPort | Out-Null
        Assert-ServiceFlags -Operation 'the repair by a standard user' -Expected $repairFlags

        $attempts = @(
            'LISTEN_PORT=9186'
            'EXTRA_FLAGS="--log.level=warn"'
            'RESET_SETTINGS=1'
            'SETTINGS_RESTORED=1'
            'REMOVE=ALL LISTEN_PORT=9186'
            'LISTEN_PORT=9186 MSIUSEREALADMINDETECTION=0'
            'LISTEN_PORT=9186 MSIUSEREALADMINDETECTION=""'
        )
        # msiexec /f ignores properties on its command line, so use /i.
        for ($i = 0; $i -lt $attempts.Count; $i++) {
            $result = Invoke-MsiexecAsUser -Credential $credential -Directory $userDir -Name "repair-user-$i" -Arguments "/i $productCode REINSTALL=ALL REINSTALLMODE=amus $($attempts[$i])"
            if ($result.ExitCode -ne 1603 -or -not $result.Rejected) {
                throw "the repair by a standard user with $($attempts[$i]) was not rejected: exit code $($result.ExitCode)"
            }
        }

        Assert-ServiceRunning -Port $systemPort | Out-Null
        Assert-ServiceFlags -Operation 'the rejected repairs' -Expected $repairFlags -Unexpected @('--log.level=warn')
    } finally {
        Disable-StandardUserRepair
        Remove-StandardUser -Credential $credential
    }
    Write-Host '::endgroup::'

    Write-Step 'Reset the settings'
    Invoke-Msiexec -Name 'reset-settings' -Arguments @('/i', "`"$HigherMsi`"", 'RESET_SETTINGS=1')
    Assert-ServiceRunning | Out-Null
    Assert-ServiceFlags -Operation 'the reset' -Expected @('--config.file=') `
        -Unexpected @('--web.listen-address', '--collectors.enabled', '--log.level')

    # The reset must also forget the earlier values, or the next run without
    # properties would bring them back.
    $remembered = Get-ItemProperty -Path $settingsKey
    foreach ($name in 'ENABLED_COLLECTORS', 'EXTRA_FLAGS') {
        $value = $remembered.PSObject.Properties[$name]
        if ($null -ne $value -and $value.Value) {
            throw "$settingsKey still remembers $name=$($value.Value) after the reset"
        }
    }

    if ($remembered.LISTEN_PORT -ne "$servicePort") {
        throw "$settingsKey remembers LISTEN_PORT=$($remembered.LISTEN_PORT) after the reset, expected $servicePort"
    }

    Invoke-Msiexec -Name 'rerun-reset' -Arguments @('/i', "`"$HigherMsi`"")
    Assert-ServiceRunning | Out-Null
    Assert-ServiceFlags -Operation 'the run after the reset' -Expected @('--config.file=') `
        -Unexpected @('--web.listen-address', '--collectors.enabled', '--log.level')
    Write-Host '::endgroup::'

    Write-Step 'Uninstall the install with settings'
    Invoke-Msiexec -Name 'uninstall-settings' -Arguments @('/x', "`"$HigherMsi`"")
    Assert-ServiceRemoved
    Assert-InstallDirRemoved
    if (Test-Path $settingsKey) {
        throw "$settingsKey still exists after uninstall"
    }

    Assert-ForeignAlive -Operation 'uninstall of the install with settings'
    Write-Host '::endgroup::'

    Write-Step 'Upgrade an install in another folder without settings'
    # Without the remembered folder, a major upgrade moved the installation
    # back to Program Files and left config.yaml behind. Windows Installer
    # quotes the executable in ImagePath only when its path has a space.
    $customDir = Join-Path $env:SystemDrive 'windows_exporter_custom'
    Invoke-Msiexec -Name 'install-folder' -Arguments @('/i', "`"$Msi`"", "APPLICATIONFOLDER=`"$customDir\`"")
    Assert-ServiceRunning | Out-Null
    Invoke-Msiexec -Name 'upgrade-folder' -Arguments @('/i', "`"$HigherMsi`"")
    Assert-ServiceRunning | Out-Null
    Assert-ServiceFlags -Operation 'the upgrade of the install in another folder' `
        -Expected @("$customDir\windows_exporter.exe", "--config.file=`"$customDir\config.yaml`"")
    if (Test-Path $installedExe) {
        throw "the upgrade of the install in $customDir installed $installedExe"
    }

    Invoke-Msiexec -Name 'uninstall-folder' -Arguments @('/x', "`"$HigherMsi`"")
    Assert-ServiceRemoved
    if (Test-Path $customDir) {
        throw "$customDir still exists after uninstall: $((Get-ChildItem -Recurse -Force -Name $customDir) -join ', ')"
    }

    Assert-ForeignAlive -Operation 'the install in another folder'
    Write-Host '::endgroup::'

    Write-Step 'Install, repair and uninstall in a folder with special characters'
    # The custom actions pass the folder to PowerShell and cmd.exe. Processes
    # that still run the installed binary must be stopped, whatever the folder
    # is called, so start one next to the service.
    $specialDir = Join-Path $env:SystemDrive "windows_exporter 100% R&D's"
    $specialExe = Join-Path $specialDir 'windows_exporter.exe'
    Invoke-Msiexec -Name 'install-special' -Arguments @('/i', "`"$Msi`"", "APPLICATIONFOLDER=`"$specialDir\`"")
    Assert-ServiceRunning | Out-Null
    Assert-ServiceFlags -Operation 'the install in a folder with special characters' `
        -Expected @($specialExe, "--config.file=`"$specialDir\config.yaml`"")

    foreach ($operation in 'repair', 'uninstall') {
        $lingering = Start-Process -FilePath $specialExe -PassThru `
            -ArgumentList "--web.listen-address=127.0.0.1:$lingeringPort", '--collectors.enabled=os' `
            -RedirectStandardOutput (Join-Path $WorkDir "lingering-$operation.stdout.log") `
            -RedirectStandardError (Join-Path $WorkDir "lingering-$operation.stderr.log")
        Wait-HttpOk -Port $lingeringPort -Path '/health' | Out-Null

        Invoke-Msiexec -Name "$operation-special" -Arguments @($(if ($operation -eq 'repair') { '/fa' } else { '/x' }), "`"$Msi`"")
        if (-not $lingering.WaitForExit(5000)) {
            Stop-Process -Id $lingering.Id -Force
            throw "the $operation did not stop the process that runs $specialExe"
        }

        Assert-ForeignAlive -Operation "$operation in a folder with special characters"
        if ($operation -eq 'repair') {
            Assert-ServiceRunning | Out-Null
        }
    }

    Assert-ServiceRemoved
    if (Test-Path -LiteralPath $specialDir) {
        throw "$specialDir still exists after uninstall: $((Get-ChildItem -Recurse -Force -Name -LiteralPath $specialDir) -join ', ')"
    }

    Write-Host '::endgroup::'

    Write-Step 'Install this build with a virtual service account'
    # The installer only sets the account. Without the Performance Monitor
    # Users group, the default collectors cannot read their counters and the
    # service exits, so grant the group after the installation and restart
    # the service, as docs/permissions.md describes. Windows resolves the
    # virtual account only once the service exists.
    $account = "NT SERVICE\$serviceName"
    Invoke-Msiexec -Name 'install-account' -Arguments @('/i', "`"$Msi`"", "SERVICE_ACCOUNT=`"$account`"")
    Set-PerformanceMonitorUser -Member $account -Add
    Restart-Service -Name $serviceName
    Assert-ServiceRunning | Out-Null
    $startName = (Get-CimInstance -ClassName Win32_Service -Filter "Name='$serviceName'").StartName
    if ($startName -ne $account) {
        throw "service $serviceName runs as $startName, expected $account"
    }

    Assert-ForeignAlive -Operation 'install with a service account'
    Write-Host '::endgroup::'

    Write-Step 'Run the install with a virtual service account again without settings'
    # The account must come from the remembered settings, not from a service
    # that Windows Installer left unchanged.
    if ((Get-ItemProperty -Path $settingsKey).SERVICE_ACCOUNT -ne $account) {
        throw "$settingsKey does not remember SERVICE_ACCOUNT $account"
    }

    Invoke-Msiexec -Name 'rerun-account' -Arguments @('/i', "`"$Msi`"")
    Assert-ServiceRunning | Out-Null
    $startName = (Get-CimInstance -ClassName Win32_Service -Filter "Name='$serviceName'").StartName
    if ($startName -ne $account) {
        throw "service $serviceName runs as $startName after a run without SERVICE_ACCOUNT, expected $account"
    }

    $restored = Select-String -Path (Join-Path $WorkDir 'rerun-account.log') -Encoding unicode -Pattern 'Property\(S\): SERVICE_ACCOUNT = '
    if ($null -eq $restored -or -not ($restored | Where-Object { $_.Line.Contains($account) })) {
        throw 'the run without SERVICE_ACCOUNT did not restore the remembered account'
    }

    Write-Host '::endgroup::'

    Write-Step 'Uninstall the install with a virtual service account'
    Set-PerformanceMonitorUser -Member $account
    Invoke-Msiexec -Name 'uninstall-account' -Arguments @('/x', "`"$Msi`"")
    Assert-ServiceRemoved
    Assert-InstallDirRemoved
    Assert-ForeignAlive -Operation 'uninstall of the install with a service account'
    Write-Host '::endgroup::'

    Write-Host 'installer test passed'
} finally {
    if (Test-ForeignAlive) {
        Stop-Process -Id $script:foreign.Id -Force
    }
}
