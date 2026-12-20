# VHS Demo 03 — 3-Tier HITL Gates (Tier 1 [y/N/edit], Tier 2 Phrase Signoff) & Headless Cron Mode
# Render with: vhs demos/03_hitl_and_headless.tape

Output demos/03_hitl_and_headless.gif
Set Shell "bash"
Set FontSize 15
Set Width 1200
Set Height 760
Set Padding 18
Set Theme "Catppuccin Mocha"
Set TypingSpeed 45ms

Hide
Sleep 1s
Enter
Type "clear"
Enter
Sleep 500ms
Show

Type "bizagent tui"
Enter
Sleep 3s

# Tier 1 Gmail invoice reminder -> opens [y/N/edit] diff modal
Type "Draft and send an overdue invoice reminder for INV-1042 using Gmail."
Enter
Sleep 3.5s
Type "e"
Sleep 1s
Tab
Sleep 500ms
Type " (Urgent)"
Sleep 500ms
Ctrl+S
Sleep 3.5s

# Tier 2 QuickBooks bill payment -> opens explicit confirmation phrase modal
Type "Pay QuickBooks vendor bill BILL-505 for CloudCo ($450.00)."
Enter
Sleep 3.5s
Type "CONFIRM PAY BILL"
Enter
Sleep 3.5s

Ctrl+C
Sleep 1s

# Headless cron JSON execution
Type 'bizagent run --headless --json "Extract totals from demos/fixtures/sample_bank_december.csv"'
Enter
Sleep 4s
