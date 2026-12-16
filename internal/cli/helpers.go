package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/sysinfo"
	"golang.org/x/term"
)

// resolveSingleDestination selects a single active storage destination from cfg.
// If destName is empty, it returns the first active (non-disabled) destination.
// If destName is specified, it matches case-insensitively and errors if missing or disabled.
func resolveSingleDestination(cfg *config.Config, destName string, localPathHint bool) (config.DestinationConfig, error) {
	if len(cfg.Destinations) == 0 {
		return config.DestinationConfig{}, fmt.Errorf("no cloud destinations configured in config.toml")
	}

	if destName != "" {
		d, _, ok := cfg.FindDestination(destName)
		if !ok {
			if localPathHint && (strings.HasPrefix(destName, "/") || strings.HasPrefix(destName, "~") || strings.HasPrefix(destName, ".")) {
				return config.DestinationConfig{}, fmt.Errorf("'%s' is a local folder path, but '--dest' selects a cloud storage provider from config.toml (e.g. 'google-drive')\n💡 Use '--to %s' to specify the local restore directory", destName, destName)
			}
			return config.DestinationConfig{}, fmt.Errorf("destination '%s' not found in configuration", destName)
		}
		if d.Disabled {
			return config.DestinationConfig{}, fmt.Errorf("destination '%s' is disabled; re-enable it first with 'castor provider enable %s'", d.Name, d.Name)
		}
		return d, nil
	}

	active := cfg.ActiveDestinations()
	if len(active) == 0 {
		return config.DestinationConfig{}, fmt.Errorf("no active storage destinations available (all destinations are disabled). Run 'castor provider list'")
	}
	return active[0], nil
}

// loadAgePrivateKeyFile reads an Age identity file, expanding ~ and skipping
// blank lines and '#' comment lines produced by age-keygen.
func loadAgePrivateKeyFile(path string) (string, error) {
	expanded := sysinfo.ExpandHome(strings.TrimSpace(path))
	data, err := os.ReadFile(expanded)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		return trimmed, nil
	}
	return "", fmt.Errorf("no secret key found in '%s'", expanded)
}

// resolveSecretKey resolves the Age secret key from flag -> CASTOR_AGE_KEY ->
// config age_private_key_file -> interactive terminal prompt (when allowed).
func resolveSecretKey(flagVal string, cfg *config.Config, promptToStderr bool, allowPrompt bool) (string, error) {
	secretKey := strings.TrimSpace(flagVal)
	if secretKey == "" {
		secretKey = strings.TrimSpace(os.Getenv("CASTOR_AGE_KEY"))
	}
	if secretKey == "" && cfg != nil && cfg.Security.AgePrivateKeyFile != "" {
		k, err := loadAgePrivateKeyFile(cfg.Security.AgePrivateKeyFile)
		if err != nil {
			return "", fmt.Errorf("failed to load security.age_private_key_file '%s': %w", cfg.Security.AgePrivateKeyFile, err)
		}
		secretKey = k
	}
	if secretKey == "" && cfg != nil && cfg.Security.Encrypt && allowPrompt {
		if noTUI || !term.IsTerminal(int(os.Stdin.Fd())) {
			return "", fmt.Errorf("archive is encrypted and stdin is non-interactive: pass '-k <key>', set CASTOR_AGE_KEY, or configure security.age_private_key_file")
		}
		if promptToStderr {
			fmt.Fprint(os.Stderr, "🔑 Enter Age Secret Key (AGE-SECRET-KEY-1...): ")
		} else {
			fmt.Print("🔑 Enter Age Secret Key (AGE-SECRET-KEY-1...): ")
		}
		keyBytes, err := term.ReadPassword(int(os.Stdin.Fd()))
		if promptToStderr {
			fmt.Fprintln(os.Stderr)
		} else {
			fmt.Println()
		}
		if err != nil {
			return "", fmt.Errorf("failed to read secret key: %w", err)
		}
		secretKey = strings.TrimSpace(string(keyBytes))
	}
	return secretKey, nil
}

// configSalts returns all candidate obfuscation salts configured in cfg
// (ObfuscationSalt first, followed by AgePublicKeys) for vault lookup.
func configSalts(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var salts []string
	if s := cfg.ObfuscationSalt(); s != "" {
		salts = append(salts, s)
	}
	salts = append(salts, cfg.Security.AgePublicKeys...)
	return salts
}
