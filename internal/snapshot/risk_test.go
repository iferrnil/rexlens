package snapshot

import "testing"

func TestClassifyFileRisk(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		file      FileChange
		wantLevel RiskLevel
		wantHigh  bool
	}{
		{
			name: "clean code file",
			file: FileChange{
				Path:      "internal/service/handler.go",
				Status:    "M",
				Additions: 10,
				Deletions: 2,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `return "ok", nil`}},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "lockfile",
			file: FileChange{
				Path:      "pnpm-lock.yaml",
				Status:    "M",
				Additions: 200,
			},
			wantLevel: RiskLockGen,
			wantHigh:  false,
		},
		{
			name: "generated protobuf",
			file: FileChange{
				Path:      "api/v1/service.pb.go",
				Status:    "M",
				Additions: 40,
			},
			wantLevel: RiskLockGen,
			wantHigh:  false,
		},
		{
			name: "deleted test file",
			file: FileChange{
				Path:      "internal/auth/login_test.go",
				Status:    "D",
				Deletions: 5,
			},
			wantLevel: RiskTestDel,
			wantHigh:  true,
		},
		{
			name: "added t.Skip in test file",
			file: FileChange{
				Path:      "internal/auth/login_test.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: "\tt.Skip(\"flaky\")"}},
				}},
			},
			wantLevel: RiskTestDel,
			wantHigh:  true,
		},
		{
			name: "heavy test deletion",
			file: FileChange{
				Path:      "src/app.spec.ts",
				Status:    "M",
				Additions: 1,
				Deletions: 25,
			},
			wantLevel: RiskTestDel,
			wantHigh:  true,
		},
		{
			name: "github workflow change",
			file: FileChange{
				Path:      ".github/workflows/ci.yml",
				Status:    "M",
				Additions: 4,
			},
			wantLevel: RiskConfig,
			wantHigh:  true,
		},
		{
			name: "dockerfile change",
			file: FileChange{
				Path:      "deploy/Dockerfile.prod",
				Status:    "A",
				Additions: 12,
			},
			wantLevel: RiskConfig,
			wantHigh:  true,
		},
		{
			name: "env example is not flagged as config risk",
			file: FileChange{
				Path:      ".env.example",
				Status:    "M",
				Additions: 2,
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "real env file is config risk",
			file: FileChange{
				Path:      ".env.local",
				Status:    "M",
				Additions: 2,
			},
			wantLevel: RiskConfig,
			wantHigh:  true,
		},
		{
			name: "known token prefix in added line",
			file: FileChange{
				Path:      "cmd/client.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `const tok = "ghp_1234567890abcdef1234"`}},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "private key header in deleted line only is ignored",
			file: FileChange{
				Path:      "cmd/client.go",
				Status:    "M",
				Deletions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineDel, Text: `-----BEGIN RSA PRIVATE KEY-----`}},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "hardcoded password in production file",
			file: FileChange{
				Path:      "config/db.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `password = "S3cr3tPr0dP@ssw0rd99"`}},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "placeholder password in production file is ignored",
			file: FileChange{
				Path:      "config/db.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `password = "your_example_password_here"`}},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "hardcoded password in test file is exempted",
			file: FileChange{
				Path:      "config/db_test.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `password = "S3cr3tPr0dP@ssw0rd99"`}},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "unicode case-folding expansion before keyword does not panic",
			file: FileChange{
				Path:      "config/i18n.go",
				Status:    "M",
				Additions: 2,
				Hunks: []Hunk{{
					Lines: []DiffLine{
						{Kind: LineAdd, Text: "İİİpassword"},
						{Kind: LineAdd, Text: `// İstanbullu; password = "S3cr3tPr0dP@ssw0rd99"`},
					},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "second keyword on same line after non-assignment mention is detected",
			file: FileChange{
				Path:      "config/auth.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `// set api_key in env; password = "S3cr3tPr0dP@ssw0rd99"`}},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "second token prefix occurrence on same line is detected",
			file: FileChange{
				Path:      "cmd/client.go",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `if strings.HasPrefix(tok, "ghp_") { tok = "ghp_1234567890abcdef" }`}},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "token placeholder and mid-identifier AKIA are ignored",
			file: FileChange{
				Path:      "cmd/client.go",
				Status:    "M",
				Additions: 2,
				Hunks: []Hunk{{
					Lines: []DiffLine{
						{Kind: LineAdd, Text: `const sample = "ghp_xxxxxxxxxxxxxxxx"`},
						{Kind: LineAdd, Text: `const MY_AKIA1234567890ABCDEF = 1`},
					},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
		{
			name: "unquoted env secret assignment is detected",
			file: FileChange{
				Path:      ".env.production",
				Status:    "M",
				Additions: 1,
				Hunks: []Hunk{{
					Lines: []DiffLine{{Kind: LineAdd, Text: `API_KEY=live_9f8e7d6c5b4a3210`}},
				}},
			},
			wantLevel: RiskSecret,
			wantHigh:  true,
		},
		{
			name: "unquoted env var expansion and plain identifier are not flagged as secrets",
			file: FileChange{
				Path:      "config/app.yaml",
				Status:    "M",
				Additions: 2,
				Hunks: []Hunk{{
					Lines: []DiffLine{
						{Kind: LineAdd, Text: `api_key: ${PROD_API_KEY_12345678}`},
						{Kind: LineAdd, Text: `password: default_database_password`},
					},
				}},
			},
			wantLevel: RiskNone,
			wantHigh:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyFileRisk(tc.file)
			if got.Level != tc.wantLevel {
				t.Fatalf("ClassifyFileRisk(%q) level = %v, want %v (reasons=%v)", tc.file.Path, got.Level, tc.wantLevel, got.Reasons)
			}
			if got.IsHighSignal() != tc.wantHigh {
				t.Fatalf("ClassifyFileRisk(%q) IsHighSignal = %v, want %v", tc.file.Path, got.IsHighSignal(), tc.wantHigh)
			}
		})
	}
}
