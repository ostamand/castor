# Output configurations
Output assets/demos/demo-3-scan-push.webm
Output assets/demos/demo-3-scan-push.mp4
Output assets/demos/demo-3-scan-push.gif

# Window aesthetic & sizing
Set Shell "bash"
Set FontSize 14
Set FontFamily "JetBrainsMono Nerd Font"
Set Width 1120
Set Height 680
Set Padding 20
Set Theme { "background": "#0c0b0c", "foreground": "#FAFCFB", "cursor": "#e2dddc", "selection": "#584e51", "black": "#0c0b0c", "brightBlack": "#584e51", "red": "#c38b7b", "brightRed": "#c38b7b", "green": "#87a9b0", "brightGreen": "#87a9b0", "yellow": "#6B5E73", "brightYellow": "#6B5E73", "blue": "#b59790", "brightBlue": "#b59790", "magenta": "#c4d8e2", "brightMagenta": "#c4d8e2", "cyan": "#a5a0b6", "brightCyan": "#a5a0b6", "white": "#FAFCFB", "brightWhite": "#e2dddc" }
Set TypingSpeed 45ms

Hide
Type "source demo/demo-3-scan-push/init_env.sh"
Enter
Type "clear"
Enter
Sleep 1s
Show

# Step 1: Inspect workspace folder containing multiple repositories & node_modules
Type "ls -l demo/demo-3-scan-push/sandbox/workspace"
Sleep 600ms
Enter
Sleep 3s

# Step 2: Auto-discover projects and exclude build junk with --scan
Type "castor add demo/demo-3-scan-push/sandbox/workspace --scan"
Sleep 600ms
Enter
Sleep 2s
# Interactive checklist appears: navigate and confirm
Down
Sleep 300ms
Down
Sleep 300ms
Up
Sleep 300ms
Enter
Sleep 3s

# Step 3: Check vault drift status before push
Type "castor status"
Sleep 600ms
Enter
Sleep 3.5s

# Step 4: Stream all discovered projects in parallel with multi-worker concurrency
Type "castor push"
Sleep 600ms
Enter
Sleep 4.5s

# Step 5: Verify all targets are encrypted and synced
Type "castor status"
Sleep 600ms
Enter
Sleep 4s

# Pause on final result
Sleep 3s
