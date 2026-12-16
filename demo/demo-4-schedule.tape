# Output configurations
Output assets/demos/demo-4-schedule.webm
Output assets/demos/demo-4-schedule.mp4
Output assets/demos/demo-4-schedule.gif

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
Type "source demo/demo-4-schedule/init_env.sh"
Enter
Type "clear"
Enter
Sleep 1s
Show

# Step 1: Check background schedule before enabling
Type "castor schedule status"
Sleep 600ms
Enter
Sleep 3.5s

# Step 2: Enable automated background backups with one command
Type "castor schedule on"
Sleep 600ms
Enter
Sleep 4s

# Step 3: Review previous backup runs, durations, and sync counts
Type "castor schedule history"
Sleep 600ms
Enter
Sleep 4s

# Step 4: Full system status showing active schedule and target health
Type "castor status"
Sleep 600ms
Enter
Sleep 4.5s
