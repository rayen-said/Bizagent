# VHS Demo 01 — First-Run BYOK Onboarding & OS Keyring Setup
# Render with: vhs demos/01_onboarding.tape

Output demos/01_onboarding.gif
Set Shell "bash"
Set FontSize 15
Set Width 1100
Set Height 680
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 45ms

Hide
Sleep 1s
Enter
Type "clear"
Enter
Sleep 500ms
Show

Type "bizagent init --provider openai --api-key sk-demo-keyring-key --daily-cap 5.00 --monthly-cap 50.00 --skip-test"
Enter
Sleep 2s

Type "bizagent daemon start"
Enter
Sleep 7s

Type "bizagent daemon status"
Enter
Sleep 3s
