# Castor Terminal Demo & Media Assets 🎬

This directory contains the self-contained demo environment, sample data sandbox, and automation scripts used to generate the flagship Castor terminal demonstration animations with [Charm's VHS](https://github.com/charmbracelet/vhs).

---

## 🚀 Quick Start: Rendering the Demo

To rebuild the Castor binary, reset the sample data sandbox, and record the animation:

```bash
# Using Makefile
make demo

# Or directly with VHS
./demo/setup_demo.sh
vhs demo.tape
```

Outputs will be compiled into both the project root and `assets/`:
- `demo.webm` (high efficiency, ~400 KB)
- `demo.mp4` (broad modern device compatibility, ~400 KB)
- `demo.gif` (GIF for GitHub READMEs, ~700 KB)

To clean up test archives and state:
```bash
make demo-clean
```

---

## 🦫 Features Covered in the Flagship Demo

The recorded tape (`demo.tape`) showcases Castor's core features in a cohesive ~35-second flow:

1. **Drift & Status Inspection (`castor status`)**
   - Displays configured targets, last backup timestamps, and the `[vault]` privacy badge for obfuscated cloud paths.
2. **Zero-Disk Streaming Backup (`castor push`)**
   - Bundles git repository state, compresses with Zstandard, encrypts on-the-fly with Age, and streams directly to destination storage with real-time Charm TUI progress indicators.
3. **Cloud Archive Inspection (`castor ls`)**
   - Lists remote archives, byte sizes, timestamps, and storage tiers directly from storage metadata without downloading or decrypting payloads.
4. **Single-File Streaming (`castor cat`)**
   - Plucks and streams a single file (`README.md`) straight to `stdout` from the remote encrypted archive without requiring full local extraction.
5. **Cryptographic Verification (`castor verify`)**
   - Verifies ciphertext SHA-256 integrity and decryptability in-memory against sidecar metadata manifests.
6. **Zero-CLI Standalone Restoration (`restore.sh`)**
   - Recovers and reconstitutes the full project from the cold-storage archive using standard unix utilities (`age`, `zstd`, `tar`, `git`) on machines without Castor installed, preserving full git commit history, branch heads, and stashes.

---

## 🌐 Embedding the Demo on Websites

### 1. Copy Assets to your Web Project
```bash
# Example for standard Vite, Astro, Next.js, or Hugo public folder
cp demo.webm demo.mp4 demo.gif /path/to/your/site/public/
```

### 2. Standard HTML5 Video Example
```html
<div class="terminal-wrapper" style="max-width: 960px; margin: 0 auto;">
  <video autoplay loop muted playsinline width="100%">
    <!-- Fastest loading, best compression -->
    <source src="/demo.webm" type="video/webm">
    
    <!-- Broadest modern fallback -->
    <source src="/demo.mp4" type="video/mp4">
    
    <!-- Legacy fallback image -->
    <img src="/demo.gif" alt="Interactive demo of the Castor CLI tool">
  </video>
</div>
```

### 3. React / Next.js / Tailwind Example
```tsx
export function CastorDemo() {
  return (
    <div className="mx-auto max-w-4xl overflow-hidden rounded-xl border border-neutral-800 shadow-2xl bg-neutral-950">
      <video
        autoPlay
        loop
        muted
        playsInline
        className="w-full h-auto block"
        aria-label="Interactive demonstration of the Castor CLI tool"
      >
        <source src="/demo.webm" type="video/webm" />
        <source src="/demo.mp4" type="video/mp4" />
        <img src="/demo.gif" alt="Interactive demo of Castor CLI" />
      </video>
    </div>
  );
}
```
