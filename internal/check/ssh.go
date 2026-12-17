package check

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type sshKeyFile struct {
	name    string
	path    string
	perm    os.FileMode
	content string
	kind    string
	weak    bool
	weakMsg string
}

var reSshKeygenBits = regexp.MustCompile(`^(\d+)\s+\S+.*\((RSA|DSA|ECDSA|ED25519)\)`)

const winACLScript = `$files = $env:DEVDOCTOR_ACL_FILES -split '\|'
foreach ($f in $files) {
  try {
    $acl = Get-Acl -LiteralPath $f
    $bad = @()
    foreach ($r in $acl.Access) {
      try { $sid = $r.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value } catch { continue }
      if ($sid -in @('S-1-1-0','S-1-5-11','S-1-5-32-545','S-1-5-32-546')) {
        if ($r.AccessControlType -eq 'Allow' -and ($r.FileSystemRights.ToString() -match 'Read|Write|Modify|FullControl')) { $bad += $sid }
      }
    }
    Write-Output ($f + '|' + ($bad -join ','))
  } catch { Write-Output ($f + '|ERR') }
}`

var winSIDNames = map[string]string{
	"S-1-1-0":      "Everyone",
	"S-1-5-11":     "Authenticated Users",
	"S-1-5-32-545": "Users",
	"S-1-5-32-546": "Guests",
}

func isAuxSSHFile(name string) bool {
	low := strings.ToLower(name)
	if strings.HasSuffix(low, ".pub") {
		return true
	}
	switch low {
	case "config", "known_hosts", "known_hosts.old", "known_hosts2", "authorized_keys", "authorized_keys2", "environment", "rc":
		return true
	}
	return false
}

func parseRSABitsFromBlob(b64 string) (int, bool) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return 0, false
	}
	rest := raw
	readString := func() ([]byte, bool) {
		if len(rest) < 4 {
			return nil, false
		}
		n := int(binary.BigEndian.Uint32(rest[:4]))
		rest = rest[4:]
		if n < 0 || len(rest) < n {
			return nil, false
		}
		v := rest[:n]
		rest = rest[n:]
		return v, true
	}
	kt, ok := readString()
	if !ok || string(kt) != "ssh-rsa" {
		return 0, false
	}
	if _, ok := readString(); !ok { // public exponent
		return 0, false
	}
	mod, ok := readString()
	if !ok || len(mod) == 0 {
		return 0, false
	}
	bits := len(mod) * 8
	if mod[0] == 0 {
		bits -= 8
	}
	return bits, bits > 0
}

type pubKeyInfo struct {
	keyType string
	bits    int
	ok      bool
}

func readPubKey(path string) pubKeyInfo {
	data, err := os.ReadFile(path)
	if err != nil {
		return pubKeyInfo{}
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return pubKeyInfo{}
	}
	info := pubKeyInfo{keyType: fields[0], ok: true}
	switch fields[0] {
	case "ssh-rsa":
		if bits, ok := parseRSABitsFromBlob(fields[1]); ok {
			info.bits = bits
		}
	case "ssh-ed25519":
		info.bits = 256
	case "ecdsa-sha2-nistp256":
		info.bits = 256
	case "ecdsa-sha2-nistp384":
		info.bits = 384
	case "ecdsa-sha2-nistp521":
		info.bits = 521
	case "ssh-dss":
		info.bits = 1024
	}
	return info
}

func pubKind(info pubKeyInfo) string {
	switch {
	case info.keyType == "ssh-ed25519":
		return "ed25519"
	case info.keyType == "ssh-rsa":
		if info.bits > 0 {
			return fmt.Sprintf("rsa-%d", info.bits)
		}
		return "rsa"
	case strings.HasPrefix(info.keyType, "ecdsa-sha2-nistp"):
		return fmt.Sprintf("ecdsa-%d", info.bits)
	case info.keyType == "ssh-dss":
		return "dsa"
	default:
		return info.keyType
	}
}

// analyzeStrength fills kind/weak/weakMsg using the private key material, its
// .pub counterpart or ssh-keygen as a last resort.
func analyzeStrength(ctx context.Context, opts Options, penv probeEnv, k *sshKeyFile) {
	pub := readPubKey(k.path + ".pub")
	if block, _ := pem.Decode([]byte(k.content)); block != nil {
		switch block.Type {
		case "RSA PRIVATE KEY":
			if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
				k.kind = fmt.Sprintf("rsa-%d", key.N.BitLen())
				if key.N.BitLen() < 2048 {
					k.weak = true
					k.weakMsg = fmt.Sprintf("RSA key ~/.ssh/%s is only %d bits; 2048 bits is the minimum and ed25519 is recommended.", k.name, key.N.BitLen())
				}
				return
			}
		case "EC PRIVATE KEY":
			if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
				k.kind = fmt.Sprintf("ecdsa-%d", key.Curve.Params().BitSize)
				if key.Curve.Params().BitSize < 256 {
					k.weak = true
					k.weakMsg = fmt.Sprintf("ECDSA key ~/.ssh/%s uses curve %s; prefer P-256 or ed25519.", k.name, key.Curve.Params().Name)
				}
				return
			}
		case "PRIVATE KEY":
			if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
				switch typed := key.(type) {
				case *rsa.PrivateKey:
					k.kind = fmt.Sprintf("rsa-%d", typed.N.BitLen())
					if typed.N.BitLen() < 2048 {
						k.weak = true
						k.weakMsg = fmt.Sprintf("RSA key ~/.ssh/%s is only %d bits; 2048 bits is the minimum and ed25519 is recommended.", k.name, typed.N.BitLen())
					}
					return
				case *ecdsa.PrivateKey:
					k.kind = fmt.Sprintf("ecdsa-%d", typed.Curve.Params().BitSize)
					if typed.Curve.Params().BitSize < 256 {
						k.weak = true
						k.weakMsg = fmt.Sprintf("ECDSA key ~/.ssh/%s uses curve %s; prefer P-256 or ed25519.", k.name, typed.Curve.Params().Name)
					}
					return
				}
			}
		case "DSA PRIVATE KEY":
			k.kind = "dsa"
			k.weak = true
			k.weakMsg = fmt.Sprintf("DSA key ~/.ssh/%s is deprecated and disabled by default in modern OpenSSH; replace it with an ed25519 key.", k.name)
			return
		}
	}
	if pub.ok {
		k.kind = pubKind(pub)
		if pub.keyType == "ssh-rsa" && pub.bits > 0 && pub.bits < 2048 {
			k.weak = true
			k.weakMsg = fmt.Sprintf("RSA key ~/.ssh/%s is only %d bits; 2048 bits is the minimum and ed25519 is recommended.", k.name, pub.bits)
		}
		if pub.keyType == "ssh-dss" {
			k.weak = true
			k.weakMsg = fmt.Sprintf("DSA key ~/.ssh/%s is deprecated and disabled by default in modern OpenSSH; replace it with an ed25519 key.", k.name)
		}
		return
	}
	sshKeygen := lookFirst("ssh-keygen", penv)
	if sshKeygen == "" {
		return
	}
	r := runCmd(ctx, minDuration(opts.Timeout, 1500*time.Millisecond), "", nil, sshKeygen, "-l", "-f", k.path)
	if r.err != nil {
		return
	}
	m := reSshKeygenBits.FindStringSubmatch(firstLine(r.out))
	if len(m) < 3 {
		return
	}
	bits, _ := strconv.Atoi(m[1])
	switch m[2] {
	case "RSA":
		k.kind = fmt.Sprintf("rsa-%d", bits)
		if bits < 2048 {
			k.weak = true
			k.weakMsg = fmt.Sprintf("RSA key ~/.ssh/%s is only %d bits; 2048 bits is the minimum and ed25519 is recommended.", k.name, bits)
		}
	case "DSA":
		k.kind = "dsa"
		k.weak = true
		k.weakMsg = fmt.Sprintf("DSA key ~/.ssh/%s is deprecated and disabled by default in modern OpenSSH; replace it with an ed25519 key.", k.name)
	case "ECDSA":
		k.kind = fmt.Sprintf("ecdsa-%d", bits)
		if bits < 256 {
			k.weak = true
			k.weakMsg = fmt.Sprintf("ECDSA key ~/.ssh/%s is only %d bits; prefer P-256 or ed25519.", k.name, bits)
		}
	case "ED25519":
		k.kind = "ed25519"
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 || a > b {
		return b
	}
	return a
}

// checkWindowsACL uses PowerShell to resolve well-known SIDs on private keys.
// It returns path -> risky principal names.
func checkWindowsACL(ctx context.Context, opts Options, penv probeEnv, paths []string) map[string][]string {
	out := map[string][]string{}
	if runtime.GOOS != "windows" || len(paths) == 0 {
		return out
	}
	ps := lookFirst("powershell", penv)
	if ps == "" {
		ps = lookFirst("pwsh", penv)
	}
	if ps == "" {
		return out
	}
	env := append(os.Environ(), "DEVDOCTOR_ACL_FILES="+strings.Join(paths, "|"))
	timeout := opts.Timeout
	if timeout < 8*time.Second {
		timeout = 8 * time.Second
	}
	r := runCmd(ctx, timeout, "", env, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", winACLScript)
	if r.err != nil && r.out == "" {
		return out
	}
	wanted := map[string]string{}
	for _, p := range paths {
		wanted[strings.ToLower(filepath.Clean(p))] = p
	}
	for _, line := range strings.Split(r.out, "\n") {
		line = strings.TrimSpace(line)
		pathPart, sidPart, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		orig, exists := wanted[strings.ToLower(filepath.Clean(pathPart))]
		if !exists || sidPart == "" || sidPart == "ERR" {
			continue
		}
		var names []string
		for _, sid := range strings.Split(sidPart, ",") {
			name := winSIDNames[strings.TrimSpace(sid)]
			if name == "" {
				name = sid
			}
			names = append(names, name)
		}
		if len(names) > 0 {
			out[orig] = names
		}
	}
	return out
}

func runSSH(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckSSH, Title: Definition(CheckSSH).Title, Category: Definition(CheckSSH).Category}
	sshDir := filepath.Join(penv.home, ".ssh")
	emitProgress(emit, CheckSSH, 0.1, "Inspecting ~/.ssh")

	dirInfo, err := os.Stat(sshDir)
	if err != nil || !dirInfo.IsDir() {
		res.Status = StatusSkip
		res.Message = "No ~/.ssh directory found — nothing to audit."
		res.Metrics = append(res.Metrics, Metric{Label: "SSH dir", Value: "~/.ssh (not present)"})
		res.Duration = time.Since(started)
		return res
	}

	entries, err := os.ReadDir(sshDir)
	if err != nil {
		res.Issues = append(res.Issues, Issue{
			Check: CheckSSH, Severity: StatusFail,
			Message: fmt.Sprintf("Could not read ~/.ssh: %v.", err),
			Hint:    "Check ownership and permissions on the directory.",
		})
		applyFindings(&res)
		res.Message = findingsMessage("SSH", res.Issues)
		res.Duration = time.Since(started)
		return res
	}

	if runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o077 != 0 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckSSH, Severity: StatusWarn,
			Message: fmt.Sprintf("~/.ssh is accessible by other users (mode %04o).", dirInfo.Mode().Perm()),
			Hint:    "Only your account should be able to enter the SSH directory.",
			Fix:     "chmod 700 ~/.ssh",
		})
	}

	var pubFiles []string
	var privates []*sshKeyFile
	configPath := filepath.Join(sshDir, "config")
	configExists := false

	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(sshDir, name)
		info, statErr := os.Stat(full)
		if statErr != nil || info.IsDir() || !info.Mode().IsRegular() {
			continue
		}
		low := strings.ToLower(name)
		if strings.HasSuffix(low, ".pub") {
			pubFiles = append(pubFiles, name)
			continue
		}
		if low == "config" {
			configExists = true
			if runtime.GOOS != "windows" && info.Mode().Perm()&0o022 != 0 {
				res.Issues = append(res.Issues, Issue{
					Check: CheckSSH, Severity: StatusFail,
					Message: fmt.Sprintf("~/.ssh/config is writable by other users (mode %04o); ssh ignores it.", info.Mode().Perm()),
					Hint:    "OpenSSH refuses to read a client config that other users can modify.",
					Fix:     "chmod 600 ~/.ssh/config",
				})
			}
			continue
		}
		if isAuxSSHFile(name) || info.Size() > 1<<20 {
			continue
		}
		data, readErr := os.ReadFile(full)
		if readErr != nil {
			continue
		}
		content := string(data)
		if strings.Contains(content, "PRIVATE KEY-----") || strings.Contains(content, "PuTTY-User-Key-File") {
			privates = append(privates, &sshKeyFile{
				name: name, path: full, perm: info.Mode().Perm(), content: content,
			})
		}
	}

	// Permissions on private keys.
	if runtime.GOOS == "windows" {
		aclPaths := make([]string, 0, len(privates))
		for _, k := range privates {
			aclPaths = append(aclPaths, k.path)
		}
		risky := checkWindowsACL(ctx, opts, penv, aclPaths)
		for _, k := range privates {
			if principals, bad := risky[k.path]; bad && len(principals) > 0 {
				res.Issues = append(res.Issues, Issue{
					Check: CheckSSH, Severity: StatusFail,
					Message: fmt.Sprintf("Private key ~/.ssh/%s is readable by other local users (%s); Windows OpenSSH will reject it.", k.name, strings.Join(principals, ", ")),
					Hint:    "Remove inherited access so only your account can read the key (cmd.exe syntax shown).",
					Fix:     fmt.Sprintf(`icacls "%s" /inheritance:r /grant:r "%%USERNAME%%:R"`, k.path),
				})
			}
		}
	} else {
		for _, k := range privates {
			if k.perm&0o077 != 0 {
				res.Issues = append(res.Issues, Issue{
					Check: CheckSSH, Severity: StatusFail,
					Message: fmt.Sprintf("Private key ~/.ssh/%s is accessible by other users (mode %04o).", k.name, k.perm),
					Hint:    "The OpenSSH client refuses private keys that other users can read.",
					Fix:     fmt.Sprintf("chmod 600 ~/.ssh/%s", k.name),
				})
			}
		}
	}

	// Key strength.
	emitProgress(emit, CheckSSH, 0.45, "Checking key types")
	for _, k := range privates {
		analyzeStrength(ctx, opts, penv, k)
		if k.weak && k.weakMsg != "" {
			res.Issues = append(res.Issues, Issue{
				Check: CheckSSH, Severity: StatusWarn,
				Message: k.weakMsg,
				Hint:    "Generate a modern key with `ssh-keygen -t ed25519 -C \"you@example.com\"`, deploy the new public key, then retire the old one.",
			})
		}
	}

	// Orphaned public keys (no private key alongside).
	for _, name := range pubFiles {
		base := strings.TrimSuffix(name, ".pub")
		privPath := filepath.Join(sshDir, base)
		if !isRegularFile(privPath) {
			res.Issues = append(res.Issues, Issue{
				Check: CheckSSH, Severity: StatusWarn,
				Message: fmt.Sprintf("Public key ~/.ssh/%s has no matching private key (~/.ssh/%s).", name, base),
				Hint:    "Remove the stale public key or restore the private key next to it.",
			})
		}
	}

	// Client config: IdentityFile targets and syntax via `ssh -G`.
	emitProgress(emit, CheckSSH, 0.7, "Validating SSH config")
	configSummary := "none"
	if configExists {
		configSummary = "~/.ssh/config"
		if data, err := os.ReadFile(configPath); err == nil {
			identityCount := 0
			for i, rawLine := range strings.Split(string(data), "\n") {
				line := strings.TrimSpace(rawLine)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) >= 2 && strings.EqualFold(fields[0], "identityfile") {
					identityCount++
					target := strings.Trim(fields[1], `"'`)
					if strings.Contains(target, "%") {
						continue
					}
					expanded := expandHome(penv.home, target)
					if !filepath.IsAbs(expanded) {
						expanded = filepath.Join(penv.home, expanded)
					}
					if !fileExists(expanded) {
						res.Issues = append(res.Issues, Issue{
							Check: CheckSSH, Severity: StatusWarn,
							Message: fmt.Sprintf("IdentityFile in ~/.ssh/config points to a missing key: %s (line %d).", target, i+1),
							Hint:    "ssh silently skips missing identity files; update the path or restore the key.",
						})
					}
				}
			}
			configSummary = fmt.Sprintf("~/.ssh/config (%s)", Plural(identityCount, "IdentityFile", "IdentityFiles"))
		}
		if sshBin := lookFirst("ssh", penv); sshBin != "" {
			r := runCmd(ctx, opts.Timeout, "", nil, sshBin, "-G", "-F", configPath, "example.invalid")
			if r.err != nil {
				res.Issues = append(res.Issues, Issue{
					Check: CheckSSH, Severity: StatusFail,
					Message: fmt.Sprintf("~/.ssh/config has an error: %s", firstNonEmpty(firstLine(r.out), errText(r))),
					Hint:    "ssh may refuse connections or silently ignore settings until the file parses.",
					Fix:     fmt.Sprintf("ssh -G -F %q example.com", configPath),
				})
			}
		}
	}

	// Metrics.
	var kinds []string
	for _, k := range privates {
		kind := k.kind
		if kind == "" {
			kind = "unknown"
		}
		kinds = append(kinds, fmt.Sprintf("%s (%s)", k.name, kind))
	}
	privLabel := "none"
	if len(privates) > 0 {
		privLabel = fmt.Sprintf("%d", len(privates))
	}
	permLabel := "tight"
	if runtime.GOOS == "windows" {
		permLabel = "ACL checked"
	}
	if len(res.Issues) > 0 {
		permLabel = "issues found"
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "SSH dir", Value: "~/.ssh"},
		Metric{Label: "Private keys", Value: privLabel, Hint: limitList(kinds, 4)},
		Metric{Label: "Public keys", Value: fmt.Sprintf("%d", len(pubFiles))},
		Metric{Label: "Config", Value: configSummary},
		Metric{Label: "Permissions", Value: permLabel},
	)

	applyFindings(&res)
	if len(res.Issues) == 0 {
		switch {
		case len(privates) == 0:
			res.Message = "~/.ssh exists but holds no private keys; nothing to fix."
		case configExists:
			res.Message = fmt.Sprintf("SSH looks healthy: %s, permissions tight and the client config parses.", Plural(len(privates), "private key", "private keys"))
		default:
			res.Message = fmt.Sprintf("SSH looks healthy: %s and permissions tight.", Plural(len(privates), "private key", "private keys"))
		}
	} else {
		res.Message = findingsMessage("SSH", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}
