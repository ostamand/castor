# Output configurations
Output assets/demos/demo-2-cat-secret.webm
Output assets/demos/demo-2-cat-secret.mp4
Output assets/demos/demo-2-cat-secret.gif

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
Type "source demo/demo-2-cat-secret/init_env.sh"
Enter
Type "clear"
Enter
Sleep 1s
Show

# Step 1: Inspect remote vault without downloading or decrypting archives
Type "castor ls"
Sleep 600ms
Enter
Sleep 3s

# Step 2: Inspect files inside the encrypted archive in-memory
Type "castor inspect api-backend"
Sleep 600ms
Enter
Sleep 3.5s

# Step 3: Stream the secret .env straight to stdout — ZERO disk writes
Type "castor cat api-backend .env"
Sleep 600ms
Enter
Sleep 3.5s

# Step 4: UNIX composability: extract a specific API key via pipe
Type "castor cat api-backend .env | grep STRIPE_SECRET_KEY"
Sleep 600ms
Enter
Sleep 4.5s

