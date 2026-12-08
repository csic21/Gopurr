# Read the actual Win32 accessibility provider, independently of Go's model.
param([switch]$Batch)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
$window = [System.Windows.Automation.AutomationElement]::FromHandle([IntPtr]::new([long]$env:GOPURR_ACCEPTANCE_HWND))
$condition = [System.Windows.Automation.PropertyCondition]::new([System.Windows.Automation.AutomationElement]::ControlTypeProperty, [System.Windows.Automation.ControlType]::TabItem)

function Assert-Page([string]$page) {
    $selected = @()
    $deadline = (Get-Date).AddSeconds(6)
    do {
        $found = New-Object System.Collections.Generic.List[string]
        try {
            $tabs = $window.FindAll([System.Windows.Automation.TreeScope]::Descendants, $condition)
            foreach ($tab in $tabs) {
                try {
                    $pattern = [System.Windows.Automation.SelectionItemPattern]$tab.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
                    if ($pattern.Current.IsSelected) {
                        $found.Add(($tab.Current.AutomationId + ":" + $tab.Current.Name))
                    }
                } catch {
                    # Skip transient UIA elements torn down mid-navigation or TabItems without SelectionItemPattern.
                }
            }
        } catch {
            # Retry until deadline if the UIA tree mutates while enumerating descendants.
        }
        $selected = @($found)
        if ($selected | Where-Object { $_.StartsWith("desktop-nav-${page}:") }) { return }
        Start-Sleep -Milliseconds 50
    } while ((Get-Date) -lt $deadline)
    throw "Actual NSH navigation expected '$page'; selected tabs: $($selected -join ', ')"
}

if ($Batch) {
    while ($null -ne ($line = [Console]::In.ReadLine())) {
        $page = $line.Trim()
        if ($page -eq '') { continue }
        try {
            Assert-Page $page
            [Console]::Out.WriteLine('OK')
        } catch {
            $msg = ($_.Exception.Message -replace '[\r\n]+', ' ')
            [Console]::Out.WriteLine("ERR: $msg")
        }
        [Console]::Out.Flush()
    }
} else {
    Assert-Page $env:GOPURR_ACCEPTANCE_PAGE
}
