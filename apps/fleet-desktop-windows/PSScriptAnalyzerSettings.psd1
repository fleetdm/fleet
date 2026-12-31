@{
    Severity     = @('Error', 'Warning')
    # These are console scripts, not a module: Write-Host is how they report progress.
    ExcludeRules = @('PSAvoidUsingWriteHost')
}
