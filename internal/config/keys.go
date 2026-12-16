package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/ostamand/castor/internal/sysinfo"
)

// CanonicalCloudKey returns the deterministic remote storage path for a target.
// Format: <namespace>/<targetName>
// Examples: "test/castor", "test/work/private", "laptop/vo2"
func CanonicalCloudKey(namespace string, targetName string) string {
	namespace = strings.Trim(namespace, "/")
	targetName = strings.Trim(targetName, "/")
	if namespace != "" && targetName != "" {
		return namespace + "/" + targetName
	}
	if namespace != "" {
		return namespace
	}
	return targetName
}

// ObfuscatedCloudKey returns an anonymous deterministic remote storage path for a target.
// Format: <namespace>/vault/<hmac-hex[:16]>
// Uses HMAC-SHA256 keyed by saltKey + ":" + namespace.
func ObfuscatedCloudKey(namespace, targetName, saltKey string) string {
	cleanNs := strings.Trim(namespace, "/")
	cleanTarget := strings.Trim(targetName, "/")
	hmacKey := []byte(saltKey + ":" + cleanNs)
	h := hmac.New(sha256.New, hmacKey)
	h.Write([]byte(cleanTarget))
	hashHex := hex.EncodeToString(h.Sum(nil))[:16]

	if cleanNs != "" {
		return cleanNs + "/vault/" + hashHex
	}
	return "vault/" + hashHex
}

// ObfuscationSalt returns the effective HMAC salt for vault path obfuscation.
// Prefers Security.ObfuscationSalt when set, falling back to the first Age public key.
func (c *Config) ObfuscationSalt() string {
	if c == nil {
		return ""
	}
	if s := strings.TrimSpace(c.Security.ObfuscationSalt); s != "" {
		return s
	}
	if len(c.Security.AgePublicKeys) > 0 {
		return strings.TrimSpace(c.Security.AgePublicKeys[0])
	}
	return ""
}

// TargetCloudKey returns the effective remote storage path for a target based on its obfuscation setting.
func TargetCloudKey(cfg *Config, target TargetConfig) string {
	ns := ""
	if cfg != nil {
		ns = cfg.Namespace
	}
	return TargetCloudKeyForNamespace(cfg, ns, target)
}

// TargetCloudKeyForNamespace returns the effective remote storage path for a target in the given namespace.
func TargetCloudKeyForNamespace(cfg *Config, namespace string, target TargetConfig) string {
	if cfg != nil && cfg.IsTargetObfuscated(target) {
		return ObfuscatedCloudKey(namespace, target.Name, cfg.ObfuscationSalt())
	}
	return CanonicalCloudKey(namespace, target.Name)
}

// ArchiveFileName returns the full archive file name, e.g. rollmind.tar.zst.age
func ArchiveFileName(targetName string, compression string, encrypted bool) string {
	ext := compression
	if ext == "zstd" || ext == "" {
		ext = "zst"
	}
	base := targetName + ".tar." + ext
	if encrypted {
		base += ".age"
	}
	return base
}

// MetadataFileName returns the sidecar metadata file name, e.g. rollmind.meta.json.age
func MetadataFileName(targetName string, encrypted bool) string {
	base := targetName + ".meta.json"
	if encrypted {
		base += ".age"
	}
	return base
}

// CleanArchiveKey strips known archive extensions and prefixes from an archive key or filename
func CleanArchiveKey(key string) string {
	clean := strings.TrimPrefix(key, "archives/")
	for _, ext := range []string{
		".tar.zst.age",
		".tar.xz.age",
		".tar.gz.age",
		".tar.age",
		".tar.zst",
		".tar.xz",
		".tar.gz",
		".tar",
	} {
		if strings.HasSuffix(clean, ext) {
			return strings.TrimSuffix(clean, ext)
		}
	}
	return clean
}

// ResolveCanonicalKey maps a target identifier (name, path, or key) to its canonical cloud key.
// Tries to match by target name first, then by local path, then by canonical key.
func ResolveCanonicalKey(identifier string, namespace string, targets []TargetConfig) string {
	cleanID := CleanArchiveKey(strings.TrimSpace(identifier))

	for _, t := range targets {
		// Match by target name
		if t.Name == cleanID {
			return CanonicalCloudKey(namespace, t.Name)
		}
		// Match by local path
		if filepath.Clean(sysinfo.ExpandHome(t.Path)) == filepath.Clean(sysinfo.ExpandHome(cleanID)) {
			return CanonicalCloudKey(namespace, t.Name)
		}
		// Match by canonical key
		if CanonicalCloudKey(namespace, t.Name) == cleanID {
			return cleanID
		}
	}

	// Match by target base name / leaf name (e.g. "cadence-agent" matches "git/cadence-agent")
	for _, t := range targets {
		if filepath.Base(t.Name) == cleanID || strings.HasSuffix(t.Name, "/"+cleanID) {
			return CanonicalCloudKey(namespace, t.Name)
		}
	}

	// If it already looks like a namespaced key, return as-is
	if strings.HasPrefix(cleanID, namespace+"/") {
		return cleanID
	}

	// Fallback: prepend namespace
	return CanonicalCloudKey(namespace, cleanID)
}

// ResolveTargetCloudKey maps an identifier (target name, local path, or cloud key) to its remote storage cloud key.
func ResolveTargetCloudKey(identifier string, cfg *Config) string {
	if cfg == nil {
		return identifier
	}
	cleanID := CleanArchiveKey(strings.TrimSpace(identifier))
	salt := cfg.ObfuscationSalt()

	for _, t := range cfg.Targets {
		// Match by target name
		if t.Name == cleanID {
			return TargetCloudKey(cfg, t)
		}
		// Match by local path
		if filepath.Clean(sysinfo.ExpandHome(t.Path)) == filepath.Clean(sysinfo.ExpandHome(cleanID)) {
			return TargetCloudKey(cfg, t)
		}
		// Match by canonical key
		if CanonicalCloudKey(cfg.Namespace, t.Name) == cleanID {
			return TargetCloudKey(cfg, t)
		}
		// Match by obfuscated cloud key
		if ObfuscatedCloudKey(cfg.Namespace, t.Name, salt) == cleanID {
			return TargetCloudKey(cfg, t)
		}
		// Match by base target name
		if filepath.Base(t.Name) == cleanID || strings.HasSuffix(t.Name, "/"+cleanID) {
			return TargetCloudKey(cfg, t)
		}
	}

	if strings.HasPrefix(cleanID, cfg.Namespace+"/") {
		return cleanID
	}
	return CanonicalCloudKey(cfg.Namespace, cleanID)
}
