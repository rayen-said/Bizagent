# VHS Demo 02 — Interactive Bubble Tea TUI & Bank CSV Summary (Polars + Glamour + Live Cost Bar)
# Render with: vhs demos/02_bank_csv_summary.tape

Output demos/02_bank_csv_summary.gif
Set Shell "bash"
Set FontSize 15
Set Width 1200
Set Height 740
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

# Toggle collapsible banner once to showcase compact mode, then restore
Ctrl+B
Sleep 1s
Ctrl+B
Sleep 1s

Type "Summarize demos/fixtures/sample_bank_december.csv grouped by vendor and highlight net cashflow."
Enter
Sleep 5s

# Scroll viewport and exit cleanly (daemon keeps running in background)
PageUp
Sleep 1s
PageDown
Sleep 1.5s
Ctrl+C
Sleep 1s
