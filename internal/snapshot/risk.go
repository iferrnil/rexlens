package snapshot

import (
	"path/filepath"
	"slices"
	"strings"
)

var (
	generatedSuffixes = []string{
		".pb.go", "_pb2.py", "_pb2.pyi", ".pb.ts", ".pb.js", ".pb.cc", ".pb.h",
		".gen.go", "_gen.go", ".generated.go",
		".g.dart", ".freezed.dart",
		".min.js", ".min.css",
		".js.map", ".css.map", ".d.ts.map",
		".snap",
	}
	skipMarkers = []string{
		"t.Skip(", "t.Skipf(", "t.SkipNow(",
		".skip(", "xit(", "xdescribe(",
		"@pytest.mark.skip", "#[ignore]",
	}
	privateKeyHeaders = []string{
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----",
		"-----BEGIN EC PRIVATE KEY-----",
		"-----BEGIN DSA PRIVATE KEY-----",
		"-----BEGIN PGP PRIVATE KEY BLOCK-----",
	}
	knownTokenPrefixes = []string{"ghp_", "gho_", "github_pat_", "sk-proj-", "sk-ant-", "xoxb-", "xoxp-"}
	secretKeywords     = []string{"api_key", "apikey", "secret_key", "access_token", "password"}
	secretPlaceholders = []string{"example", "dummy", "test", "fake", "placeholder", "your_", "changeme", "xxxx", "<"}
)

// RiskLevel ranks the review attention priority of a changed file.
type RiskLevel uint8

// Supported file risk levels in ascending severity.
const (
	RiskNone RiskLevel = iota
	RiskLockGen
	RiskTestDel
	RiskConfig
	RiskSecret
)

// FileRisk describes lightweight heuristic risk signals detected on a FileChange.
type FileRisk struct {
	Level   RiskLevel `json:"level"`
	Reasons []string  `json:"reasons,omitempty"`
}

// IsHighSignal reports whether the risk warrants elevated reviewer attention
// (deleted/skipped tests, config/CI/infra changes, or possible secrets).
func (r FileRisk) IsHighSignal() bool {
	return r.Level >= RiskTestDel
}

// Summary returns a concise comma-separated summary of risk reasons.
func (r FileRisk) Summary() string {
	return strings.Join(r.Reasons, ", ")
}

// IsGeneratedOrLockfile reports whether path is a known lockfile or generated artifact.
func IsGeneratedOrLockfile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "go.sum",
		"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb",
		"shrinkwrap.yaml", "npm-shrinkwrap.json",
		"cargo.lock", "poetry.lock", "uv.lock", "pdm.lock", "pipfile.lock",
		"gemfile.lock", "composer.lock", "podfile.lock", "package.resolved",
		"pubspec.lock", "packages.lock.json", "gradle.lockfile", "flake.lock", "mix.lock":
		return true
	}
	return slices.ContainsFunc(generatedSuffixes, func(suf string) bool {
		return strings.HasSuffix(base, suf)
	})
}

// ClassifyFileRisk performs fast, pure-memory heuristics on a FileChange to highlight
// potential AI diff risks (secrets, infra/CI config, deleted/skipped tests, lockfiles).
func ClassifyFileRisk(f FileChange) FileRisk {
	var risk FileRisk
	addSignal := func(lvl RiskLevel, reason string) {
		risk.Level = max(risk.Level, lvl)
		risk.Reasons = append(risk.Reasons, reason)
	}

	isGen := IsGeneratedOrLockfile(f.Path)
	if hasPotentialSecret(f) {
		addSignal(RiskSecret, "possible secret")
	}
	if !isGen && isConfigOrInfraPath(f.Path) {
		addSignal(RiskConfig, "config/CI/infra")
	}
	if isTestDeletedOrSkipped(f) {
		addSignal(RiskTestDel, "test deleted/skipped")
	}
	if isGen {
		addSignal(RiskLockGen, "generated/lockfile")
	}
	return risk
}

func isTestFilePath(relPath string) bool {
	slash := strings.ToLower(filepath.ToSlash(relPath))
	base := filepath.Base(slash)
	if strings.Contains(slash, "/__tests__/") || strings.HasPrefix(slash, "__tests__/") {
		return true
	}
	if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_test.py") || (strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py")) {
		return true
	}
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

func isConfigOrInfraPath(relPath string) bool {
	slash := strings.ToLower(filepath.ToSlash(relPath))
	base := filepath.Base(slash)

	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return !strings.HasSuffix(base, ".example") && !strings.HasSuffix(base, ".sample") && !strings.HasSuffix(base, ".template")
	}

	switch base {
	case "dockerfile", "makefile", "gnumakefile", "jenkinsfile",
		"compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml",
		".gitlab-ci.yml", ".gitlab-ci.yaml",
		"go.mod", "package.json", "cargo.toml", "pyproject.toml":
		return true
	}
	if strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile") {
		return true
	}
	if strings.HasPrefix(base, "docker-compose.") && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml")) {
		return true
	}
	if strings.HasPrefix(slash, ".github/workflows/") || strings.Contains(slash, "/.github/workflows/") {
		return true
	}
	ext := filepath.Ext(base)
	return ext == ".tf" || ext == ".tfvars"
}

func isTestDeletedOrSkipped(f FileChange) bool {
	if !isTestFilePath(f.Path) {
		return false
	}
	if f.Status == "D" || (f.Deletions >= 10 && f.Deletions > f.Additions*2) {
		return true
	}
	if f.Binary || f.Truncated {
		return false
	}
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			if l.Kind == LineAdd && slices.ContainsFunc(skipMarkers, func(m string) bool {
				return strings.Contains(l.Text, m)
			}) {
				return true
			}
		}
	}
	return false
}

func hasPotentialSecret(f FileChange) bool {
	if f.Binary || f.Truncated {
		return false
	}
	isTestOrDoc := isTestFilePath(f.Path) || isDocOrExamplePath(f.Path)
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			if l.Kind != LineAdd {
				continue
			}
			if containsPrivateKeyHeader(l.Text) || containsKnownTokenPrefix(l.Text) {
				return true
			}
			if !isTestOrDoc && containsHardcodedSecretAssign(l.Text) {
				return true
			}
		}
	}
	return false
}

func isDocOrExamplePath(relPath string) bool {
	slash := strings.ToLower(filepath.ToSlash(relPath))
	base := filepath.Base(slash)
	switch filepath.Ext(base) {
	case ".md", ".markdown", ".txt", ".rst":
		return true
	}
	return strings.Contains(base, "example") || strings.Contains(base, "sample") || strings.Contains(base, "template")
}

func containsPrivateKeyHeader(line string) bool {
	return slices.ContainsFunc(privateKeyHeaders, func(hdr string) bool {
		return strings.Contains(line, hdr)
	})
}

func containsKnownTokenPrefix(line string) bool {
	for _, p := range knownTokenPrefixes {
		if hasTokenPrefixMatch(line, p, 12, tokenRunLen) {
			return true
		}
	}
	if hasTokenPrefixMatch(line, "AKIA", 16, upperAlnumRunLen) {
		return true
	}
	return hasTokenPrefixMatch(line, "AIza", 31, tokenRunLen)
}

func hasTokenPrefixMatch(line, prefix string, minRun int, runLen func(string) int) bool {
	offset := 0
	for offset < len(line) {
		rel := strings.Index(line[offset:], prefix)
		if rel < 0 {
			return false
		}
		idx := offset + rel
		after := idx + len(prefix)
		if idx == 0 || !isTokenByte(line[idx-1]) {
			if n := runLen(line[after:]); n >= minRun {
				val := strings.ToLower(line[after : after+n])
				if !isSecretPlaceholder(val) {
					return true
				}
			}
		}
		offset = after
	}
	return false
}

func isTokenByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

func isSecretPlaceholder(lowerVal string) bool {
	return slices.ContainsFunc(secretPlaceholders, func(placeholder string) bool {
		return strings.Contains(lowerVal, placeholder)
	})
}

func tokenRunLen(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if !isTokenByte(s[i]) {
			break
		}
		n++
	}
	return n
}

func upperAlnumRunLen(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		isUA := (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isUA {
			break
		}
		n++
	}
	return n
}

func containsHardcodedSecretAssign(line string) bool {
	if len(line) < 18 || !strings.ContainsAny(line, "=:") {
		return false
	}
	lower := strings.ToLower(line)
	for _, kw := range secretKeywords {
		offset := 0
		for offset < len(lower) {
			rel := strings.Index(lower[offset:], kw)
			if rel < 0 {
				break
			}
			after := offset + rel + len(kw)
			if hasSecretAssignValue(lower[after:]) {
				return true
			}
			offset = after
		}
	}
	return false
}

func hasSecretAssignValue(rest string) bool {
	sepIdx := strings.IndexAny(rest, "=:")
	if sepIdx < 0 || sepIdx > 8 {
		return false
	}
	after := strings.TrimSpace(rest[sepIdx+1:])
	if len(after) < 16 {
		return false
	}
	quote := after[0]
	if quote == '"' || quote == '\'' {
		endQ := strings.IndexByte(after[1:], quote)
		if endQ < 16 {
			return false
		}
		val := after[1 : 1+endQ]
		if strings.ContainsAny(val, " \t${}") {
			return false
		}
		return !isSecretPlaceholder(val)
	}

	end := strings.IndexAny(after, " \t\r\n,;#")
	val := after
	if end >= 0 {
		val = after[:end]
	}
	if len(val) < 16 || strings.ContainsAny(val, "${}()[]<>\\/") {
		return false
	}
	if !strings.ContainsAny(val, "0123456789") {
		return false
	}
	return !isSecretPlaceholder(val)
}
