# Output configurations
Output assets/demos/demo-1-onboard.webm
Output assets/demos/demo-1-onboard.mp4
Output assets/demos/demo-1-onboard.gif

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
Type "source demo/demo-1-onboard/init_env.sh"
Enter
Type "clear"
Enter
Sleep 1s
Show

# Step 1: Guided onboarding with zero-knowledge Age encryption
Type "castor init"
Sleep 600ms
Enter
Sleep 1s
# Select namespace "workstation" (default)
Enter
Sleep 800ms
# Select "Local or External Drive / NAS" (Option 4)
Down
Sleep 250ms
Down
Sleep 250ms
Down
Sleep 250ms
Space
Sleep 600ms
Enter
Sleep 1s
# Accept default local vault path (~/Backups/castor)
Enter
Sleep 800ms
# Create a new secure encryption key for me (default)
Enter
Sleep 1.5s
# Confirm secret key stored (select Affirmative "Yes, I've saved it")
Left
Sleep 400ms
Enter
Sleep 3.5s

# Step 2: Add secondary destination for multi-cloud / offsite redundancy
Type "castor destination add local ~/Backups/nas-mirror --name nas-vault"
Sleep 600ms
Enter
Sleep 3.5s

# Step 3: Inspect active storage destinations
Type "castor destination list"
Sleep 600ms
Enter
Sleep 3.5s

# Step 4: Register project target
Type "castor add ~/projects/acme-service"
Sleep 600ms
Enter
Sleep 3.5s

# Step 5: Fan-out streaming push to ALL destinations simultaneously
Type "castor push"
Sleep 600ms
Enter
Sleep 4s

# Step 6: Verify status across all vaults
Type "castor status"
Sleep 600ms
Enter
Sleep 4.5s

# Pause on final result
Sleep 4s
Sleep 3s
