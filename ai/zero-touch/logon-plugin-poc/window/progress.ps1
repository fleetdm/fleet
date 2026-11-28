# Read-only Fleet progress window for the logon screen (POC). ztagent launches it as SYSTEM on winsta0\Winlogon.
# It only reads C:\ProgramData\FleetZT\state.json and takes no input; it closes itself once setup is ready.
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$dir = 'C:\ProgramData\FleetZT'
$fleetBlack = [Drawing.Color]::FromArgb(25, 33, 71)
$vibrant = [Drawing.Color]::FromArgb(106, 103, 254)
$green = [Drawing.Color]::FromArgb(61, 184, 124)
$muted = [Drawing.Color]::FromArgb(160, 166, 196)
$font = { param($size, $bold) New-Object Drawing.Font('Segoe UI', $size, $(if ($bold) { [Drawing.FontStyle]::Bold } else { [Drawing.FontStyle]::Regular })) }

$f = New-Object Windows.Forms.Form
$f.FormBorderStyle = 'None'; $f.WindowState = 'Maximized'; $f.TopMost = $true; $f.ShowInTaskbar = $false
$f.BackColor = $fleetBlack; $f.ControlBox = $false

$panel = New-Object Windows.Forms.Panel
$panel.Width = 620; $panel.Height = 560; $panel.BackColor = $fleetBlack
$f.Controls.Add($panel)
$center = { $panel.Left = [int](($f.ClientSize.Width - $panel.Width) / 2); $panel.Top = [int](($f.ClientSize.Height - $panel.Height) / 2) }
$f.Add_Resize($center); $f.Add_Shown($center)

$title = New-Object Windows.Forms.Label
$title.Text = 'Setting up your computer'; $title.Font = & $font 24 $true; $title.ForeColor = 'White'
$title.AutoSize = $true; $title.Left = 0; $title.Top = 0
$panel.Controls.Add($title)

$sub = New-Object Windows.Forms.Label
$sub.Font = & $font 12 $false; $sub.ForeColor = $muted; $sub.Left = 2; $sub.Top = 60; $sub.Width = 600; $sub.Height = 56
$panel.Controls.Add($sub)

$qr = New-Object Windows.Forms.PictureBox
$qr.SizeMode = 'Zoom'; $qr.Width = 240; $qr.Height = 240; $qr.Left = 2; $qr.Top = 130; $qr.BackColor = 'White'
if (Test-Path "$dir\qr.png") { $qr.Image = [Drawing.Image]::FromFile("$dir\qr.png") }
$panel.Controls.Add($qr)

$rows = @()
for ($i = 0; $i -lt 8; $i++) {
  $l = New-Object Windows.Forms.Label
  $l.Font = & $font 14 $false; $l.AutoSize = $true; $l.Left = 2; $l.Top = 140 + 44 * $i; $l.Visible = $false
  $panel.Controls.Add($l); $rows += $l
}

$brand = New-Object Windows.Forms.Label
$brand.Text = 'Managed by Fleet'; $brand.Font = & $font 10 $false; $brand.ForeColor = $muted; $brand.AutoSize = $true; $brand.Left = 2; $brand.Top = 520
$panel.Controls.Add($brand)

$done = [string][char]0x2713; $doing = [string][char]0x25CF; $todo = [string][char]0x25CB
$render = {
  try { $s = Get-Content "$dir\state.json" -Raw -ErrorAction Stop | ConvertFrom-Json } catch { return }
  if ($s.phase -eq 'ready' -or $s.phase -eq 'done') { $f.Close(); return }
  if ($s.phase -eq 'signin') {
    $sub.Text = 'Scan the code with your phone and sign in with your work account.'
    $qr.Visible = $true
    foreach ($r in $rows) { $r.Visible = $false }
    return
  }
  $qr.Visible = $false
  $first = ($s.name -split ' ')[0]
  $sub.Text = "Hi $first. Fleet is installing your company's apps and settings. You can sign in when it's done."
  for ($i = 0; $i -lt $rows.Count; $i++) {
    $r = $rows[$i]
    if ($i -ge $s.steps.Count) { $r.Visible = $false; continue }
    $st = $s.steps[$i]
    switch ($st.state) {
      'done'    { $r.Text = "$done  $($st.name)"; $r.ForeColor = $green }
      'running' { $r.Text = "$doing  $($st.name)"; $r.ForeColor = 'White'; $r.Font = & $font 14 $true }
      'skipped' { $r.Text = "$todo  $($st.name) (skipped)"; $r.ForeColor = $muted }
      default   { $r.Text = "$todo  $($st.name)"; $r.ForeColor = $muted; $r.Font = & $font 14 $false }
    }
    if ($st.state -ne 'running') { $r.Font = & $font 14 $false }
    $r.Visible = $true
  }
}
$t = New-Object Windows.Forms.Timer; $t.Interval = 500; $t.Add_Tick($render); $t.Start()
$f.Add_Load($render)
[void]$f.ShowDialog()
