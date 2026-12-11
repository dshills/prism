package redact

import (
	"strings"
	"testing"
)

func TestSecrets_APIKeys(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"AWS access key", "AKIAIOSFODNN7EXAMPLE"},
		{"Bearer token", "Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
		{"Generic API key assignment", `api_key = "sk-1234567890abcdefghijklmn"`},
		{"JWT", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
		{"Private key", "-----BEGIN PRIVATE KEY-----"},
		{"GitHub token", "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij"},
		{"Slack token", "xoxb-123456789-abcdefghij"},
		{"Anthropic key", "sk-ant-abcdefghijklmnopqrstuvwxyz"},
		{"OpenAI key", "sk-abcdefghijklmnopqrstuvwxyz"},
		{"OpenAI project key", "sk-proj-abc123_XYZ789-0123456789abcdef"},
		{"Go short var secret", `secret := "super-secret-value-123"`},
		{"Go short var API key", `apiKey := "abcdef1234567890abcdef1234"`},
		{"Secret assignment", `password = "my-super-secret-password-123"`},
		{"Token assignment", `token: "abcdef1234567890abcdef1234567890"`},
		{"Unquoted password", `password=mysecretvalue123`},
		{"Unquoted password with paren", `password=correct(horsebattery`},
		{"Unquoted token", `secret=abcdefghijklmnop`},
		{"Postgres connection", `postgres://admin:s3cret@db.example.com:5432/mydb`},
		{"MongoDB connection", `mongodb://root:password123@mongo.host:27017/app`},
		{"Redis connection", `redis://default:secretpass@redis.host:6379`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Secrets(tt.input)
			if strings.Contains(result, tt.input) && result != placeholder {
				// The original secret text should not survive redaction
				// (unless the whole thing became [REDACTED])
				if result != placeholder {
					// Check it was at least partially redacted
					if !strings.Contains(result, placeholder) {
						t.Errorf("Expected redaction for %s, got: %s", tt.name, result)
					}
				}
			}
		})
	}
}

func TestSecrets_NoFalsePositives(t *testing.T) {
	inputs := []string{
		"just some normal code",
		"func main() { fmt.Println(\"hello\") }",
		"x := 42",
		"// this is a comment about API design",
	}
	for _, input := range inputs {
		result := Secrets(input)
		if result != input {
			t.Errorf("False positive redaction:\n  input:  %s\n  output: %s", input, result)
		}
	}
}

func TestShouldRedactPath(t *testing.T) {
	patterns := []string{"**/.env", "**/*secrets*", "deploy/keys/**"}

	tests := []struct {
		path string
		want bool
	}{
		{".env", true},
		{"config/.env", true},
		{"secrets.yaml", true},
		{"my-secrets-file.json", true},
		{"config/secrets/db.yaml", true}, // inside a directory the pattern matches
		{"deploy/keys/prod/signing.pem", true},
		{"deploy/keys.md", false},
		{"main.go", false},
		{"config/app.json", false},
	}

	for _, tt := range tests {
		got := ShouldRedactPath(tt.path, patterns)
		if got != tt.want {
			t.Errorf("ShouldRedactPath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestContent_PathRedaction(t *testing.T) {
	result := Content("some content", ".env", []string{"**/.env"})
	if !strings.Contains(result, placeholder) {
		t.Error("Expected path-based redaction for .env file")
	}
	if strings.Contains(result, "some content") {
		t.Error("Content should be fully redacted for .env file")
	}
}

func TestContent_SecretRedaction(t *testing.T) {
	input := `API_KEY = "sk-ant-abcdefghijklmnopqrstuvwxyz"`
	result := Content(input, "main.go", []string{"**/.env"})
	if strings.Contains(result, "sk-ant-") {
		t.Error("Expected secret to be redacted in content")
	}
}

func TestSecrets_FullPEMBlocks(t *testing.T) {
	pem := "-----BEGIN EC PRIVATE KEY-----\n" +
		"MHcCAQEEIP2p8zK9V7q1N0a2B3c4D5e6F7g8H9i0J1k2L3m4N5o6\n" +
		"oAo=\n" +
		"-----END EC PRIVATE KEY-----"
	got := Secrets(pem)
	if strings.Contains(got, "BEGIN EC") || strings.Contains(got, "MHcCAQEE") || strings.Contains(got, "oAo=") || strings.Contains(got, "END EC") {
		t.Errorf("full PEM block (including short final base64 line) leaked: %q", got)
	}
	if strings.Count(got, "\n") != strings.Count(pem, "\n") {
		t.Errorf("PEM redaction changed line count: got %d newlines, want %d", strings.Count(got, "\n"), strings.Count(pem, "\n"))
	}

	// Indented / embedded in Go raw string literal.
	embedded := "+const k = `-----BEGIN RSA PRIVATE KEY-----\n" +
		"+    MIIEowIBAAKCAQEA\n" +
		"+    ABCD\n" +
		"+-----END RSA PRIVATE KEY-----`\n" +
		"+func after() {}\n"
	gotEmb := Secrets(embedded)
	if strings.Contains(gotEmb, "BEGIN RSA") || strings.Contains(gotEmb, "MIIEowIB") || strings.Contains(gotEmb, "ABCD") || strings.Contains(gotEmb, "END RSA") {
		t.Errorf("embedded/indented PEM leaked: %q", gotEmb)
	}
	if !strings.Contains(gotEmb, "+func after() {}") {
		t.Errorf("embedded PEM redaction swallowed following line: %q", gotEmb)
	}

	truncated := "+-----BEGIN OPENSSH PRIVATE KEY-----\n" +
		"+b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAAB\n" +
		"+AAAAMwAAAAtzc2gtZWQyNTUxOQAAACBExampleKeyBody12345678\n" +
		"+not base64 code line"
	gotTrunc := Secrets(truncated)
	if strings.Contains(gotTrunc, "b3BlbnNzaC") || strings.Contains(gotTrunc, "ExampleKeyBody") {
		t.Errorf("truncated PEM body leaked: %q", gotTrunc)
	}
	if !strings.Contains(gotTrunc, "+not base64 code line") {
		t.Errorf("truncated PEM redaction swallowed following code line: %q", gotTrunc)
	}

	// Truncated PGP block with blank line after armor header must still redact payload.
	pgp := "+-----BEGIN PGP PRIVATE KEY BLOCK-----\n" +
		"+Version: GnuPG v2\n" +
		"+\n" +
		"+lQOYBGBexampleBase64PayloadLine1234567890abcd\n" +
		"+=ABCD\n" +
		"diff --git a/other.go b/other.go\n" +
		"+func KeepMe() {}\n"
	gotPGP := Secrets(pgp)
	if strings.Contains(gotPGP, "lQOYBGBexample") {
		t.Errorf("PGP body after blank line leaked: %q", gotPGP)
	}
	if !strings.Contains(gotPGP, "diff --git a/other.go b/other.go") || !strings.Contains(gotPGP, "+func KeepMe() {}") {
		t.Errorf("PEM/PGP redaction swallowed unrelated file section: %q", gotPGP)
	}

	// Concatenated Go string literals holding a PEM key must be redacted.
	concat := "+key := \"-----BEGIN PRIVATE KEY-----\\n\" +\n" +
		"+\"MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQC\\n\" +\n" +
		"+\"-----END PRIVATE KEY-----\\n\"\n" +
		"+return key\n"
	gotConcat := Secrets(concat)
	if strings.Contains(gotConcat, "MIIEvgIBADAN") || strings.Contains(gotConcat, "BEGIN PRIVATE") || strings.Contains(gotConcat, "END PRIVATE") {
		t.Errorf("concatenated string literal PEM leaked: %q", gotConcat)
	}
	if !strings.Contains(gotConcat, "+return key") {
		t.Errorf("concatenated PEM redaction swallowed following line: %q", gotConcat)
	}

	// PEM key spanning two hunks of the same file must redact both hunks while keeping hunk header.
	multiHunk := "@@ -1,3 +1,3 @@\n" +
		"+-----BEGIN RSA PRIVATE KEY-----\n" +
		"+MIIEowIBAAKCAQEAFirstHunkPayload\n" +
		"@@ -20,3 +20,3 @@\n" +
		"+SecondHunkBase64PayloadLine123456\n" +
		"+-----END RSA PRIVATE KEY-----\n" +
		"+func afterKey() {}\n"
	gotHunk := Secrets(multiHunk)
	if strings.Contains(gotHunk, "FirstHunkPayload") || strings.Contains(gotHunk, "SecondHunkBase64Payload") {
		t.Errorf("multi-hunk PEM body leaked: %q", gotHunk)
	}
	if !strings.Contains(gotHunk, "@@ -20,3 +20,3 @@") || !strings.Contains(gotHunk, "+func afterKey() {}") {
		t.Errorf("multi-hunk PEM redaction broke hunk header or trailing code: %q", gotHunk)
	}

	// Commented-out PEM block (with trailing comment and horizontal whitespace in base64).
	commented := "// -----BEGIN PRIVATE KEY-----\n" +
		"// MIIEvgIB ADANBgkqhkiG9w0BAQEFAASCBK // fragment\n" +
		"\\ No newline at end of file\n" +
		"// -----END PRIVATE KEY-----\n" +
		"func ok() {}\n"
	gotComm := Secrets(commented)
	if strings.Contains(gotComm, "MIIEvgIB") || strings.Contains(gotComm, "ADANBgkqhkiG9w0") || strings.Contains(gotComm, "BEGIN PRIVATE") || strings.Contains(gotComm, "END PRIVATE") {
		t.Errorf("commented PEM leaked: %q", gotComm)
	}
	if !strings.Contains(gotComm, "func ok() {}") {
		t.Errorf("commented PEM swallowed following code: %q", gotComm)
	}

	multiFrag := "+key := \"-----BEGIN PRIVATE KEY-----\\n\" +\n" +
		"+\"MIIEvgIB\\n\" + \"ADANBgkqhkiG9w0\\n\" + // key body fragment\n" +
		"+\"-----END PRIVATE KEY-----\\n\"\n"
	gotFrag := Secrets(multiFrag)
	if strings.Contains(gotFrag, "MIIEvgIB") || strings.Contains(gotFrag, "ADANBgkq") {
		t.Errorf("multi-fragment string literal PEM leaked: %q", gotFrag)
	}

	// Top-truncated multi-hunk key with inline payload preceding END marker.
	tailOnly := "@@ -1,2 +1,2 @@\n" +
		"+MIIEvgIBADANBgkqhkiG9w0EarlierHunk\n" +
		"@@ -15,3 +15,3 @@\n" +
		"+MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBK\n" +
		"+\"TrailingPayload\\n-----END PRIVATE KEY-----\"\n" +
		"+return nil\n"
	gotTail := Secrets(tailOnly)
	if strings.Contains(gotTail, "EarlierHunk") || strings.Contains(gotTail, "MIIEvgIBADAN") || strings.Contains(gotTail, "TrailingPayload") || strings.Contains(gotTail, "END PRIVATE") {
		t.Errorf("top-truncated PEM tail leaked: %q", gotTail)
	}
	if !strings.Contains(gotTail, "+return nil") {
		t.Errorf("top-truncated PEM swallowed trailing code: %q", gotTail)
	}

	// Removed SQL-commented PEM block (lines start with "--- ").
	sqlRemoved := "--- -----BEGIN PRIVATE KEY-----\n" +
		"--- MIIEvgIBADANBgkqhkiG9w0SQLPayload\n" +
		"--- -----END PRIVATE KEY-----\n" +
		" SELECT 1;\n"
	gotSQL := Secrets(sqlRemoved)
	if strings.Contains(gotSQL, "SQLPayload") || strings.Contains(gotSQL, "BEGIN PRIVATE") || strings.Contains(gotSQL, "END PRIVATE") {
		t.Errorf("removed SQL-commented PEM leaked: %q", gotSQL)
	}
	if !strings.Contains(gotSQL, "SELECT 1;") {
		t.Errorf("removed SQL-commented PEM swallowed trailing SQL: %q", gotSQL)
	}

	// Two escaped single-line PEM blocks on the same physical line.
	twoInline := `keys := []string{"-----BEGIN PRIVATE KEY-----\nFirstSecretBody\n-----END PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----\nSecondSecretBody\n-----END RSA PRIVATE KEY-----"}`
	gotTwo := Secrets(twoInline)
	if strings.Contains(gotTwo, "FirstSecretBody") || strings.Contains(gotTwo, "SecondSecretBody") {
		t.Errorf("multiple inline PEM blocks on one line leaked: %q", gotTwo)
	}

	// Markdown blockquoted PEM and custom PEM header on truncated block.
	quoted := "> -----BEGIN PRIVATE KEY-----\n" +
		"> X-Custom-Header: value\n" +
		"> MIIEvgIBADANBgkqhkiG9w0QuotedPayload\n"
	gotQuoted := Secrets(quoted)
	if strings.Contains(gotQuoted, "QuotedPayload") || strings.Contains(gotQuoted, "BEGIN PRIVATE") {
		t.Errorf("blockquoted/custom-header PEM leaked: %q", gotQuoted)
	}

	// Bottom-truncated key spanning a second hunk must redact payload in the
	// later hunk (including short valid base64 lines like "true") without
	// swallowing non-armor code lines.
	truncMulti := "@@ -1,2 +1,2 @@\n" +
		"+-----BEGIN RSA PRIVATE KEY-----\n" +
		"+MIIEowIBAAKCAQEAHunk1Payload\n" +
		"@@ -20,3 +20,3 @@\n" +
		"+true\n" +
		"+MIIEowIBAAKCAQEAHunk2Payload\n" +
		"+return nil\n"
	gotTruncMulti := Secrets(truncMulti)
	if strings.Contains(gotTruncMulti, "Hunk1Payload") || strings.Contains(gotTruncMulti, "Hunk2Payload") || strings.Contains(gotTruncMulti, "+true\n") {
		t.Errorf("bottom-truncated multi-hunk PEM leaked: %q", gotTruncMulti)
	}
	if !strings.Contains(gotTruncMulti, "+return nil") {
		t.Errorf("bottom-truncated PEM swallowed ordinary return statement: %q", gotTruncMulti)
	}

	// Closed BEGIN..END block with short all-lowercase base64 line ("aaaa").
	lowerPEM := "-----BEGIN PRIVATE KEY-----\n" +
		"aaaa\n" +
		"MIIEvgIBADANBgkqhkiG9w0LowercaseNeighbor\n" +
		"-----END PRIVATE KEY-----\n"
	gotLower := Secrets(lowerPEM)
	if strings.Contains(gotLower, "aaaa") || strings.Contains(gotLower, "LowercaseNeighbor") {
		t.Errorf("closed PEM block with short lowercase line leaked: %q", gotLower)
	}

	// Top-truncated PEM with short lowercase line ("aaaa") immediately before END.
	topLower := "@@ -10,3 +10,3 @@\n" +
		"+MIIEvgIBADANBgkqhkiG9w0TopLowerBody\n" +
		"+aaaa\n" +
		"+-----END PRIVATE KEY-----\n"
	gotTopLower := Secrets(topLower)
	if strings.Contains(gotTopLower, "TopLowerBody") || strings.Contains(gotTopLower, "aaaa") {
		t.Errorf("top-truncated PEM with short lowercase tail leaked: %q", gotTopLower)
	}

	// Bottom-truncated PEM built with `key += "..."` assignments.
	assignTrunc := "+key := \"-----BEGIN PRIVATE KEY-----\\n\"\n" +
		"+key += \"MIIEvgIBADANBgkqhkiG9w0AssignBody\\n\"\n" +
		"+return key\n"
	gotAssign := Secrets(assignTrunc)
	if strings.Contains(gotAssign, "AssignBody") {
		t.Errorf("assignment-wrapped truncated PEM leaked: %q", gotAssign)
	}
	if !strings.Contains(gotAssign, "+return key") {
		t.Errorf("assignment-wrapped PEM swallowed trailing return: %q", gotAssign)
	}

	// Adjacent END and BEGIN markers on the same line: redact preceding
	// top-truncated key AND the following key block.
	adj := "+MIIEvgIBADANBgkqhkiG9w0FirstTopTrunc\n" +
		"+true\n" +
		"+-----END PRIVATE KEY----- -----BEGIN RSA PRIVATE KEY-----\n" +
		"+MIIEowIBAAKCAQEASecondKeyBody\n" +
		"+-----END RSA PRIVATE KEY-----\n"
	gotAdj := Secrets(adj)
	if strings.Contains(gotAdj, "FirstTopTrunc") || strings.Contains(gotAdj, "SecondKeyBody") || strings.Contains(gotAdj, "END PRIVATE") || strings.Contains(gotAdj, "BEGIN RSA") {
		t.Errorf("adjacent END/BEGIN markers leaked key payload: %q", gotAdj)
	}

	// Truncated PEM inside Python byte strings with line continuation.
	pyBytes := "+key = (\n" +
		"+    b\"-----BEGIN PRIVATE KEY-----\\n\" \\\n" +
		"+    b\"MIIEvgIBADANBgkqhkiG9w0PyBytesBody\\n\"\n" +
		"+)\n"
	gotPy := Secrets(pyBytes)
	if strings.Contains(gotPy, "PyBytesBody") {
		t.Errorf("Python byte-string truncated PEM leaked: %q", gotPy)
	}

	// Function-call wrapped PEM fragments with comments and standalone newline literals.
	callWrap := "+parts = append(parts, \"-----BEGIN PRIVATE KEY-----\")\n" +
		"+// middle comment between fragments\n" +
		"+parts = append(parts, \"\\n\")\n" +
		"+parts = append(parts, \"MIIEvgIBADANBgkqhkiG9w0CallWrapped\" + \"\\n\")\n" +
		"+parts = append(parts, \"-----END PRIVATE KEY-----\")\n" +
		"+return parts\n"
	gotCall := Secrets(callWrap)
	if strings.Contains(gotCall, "CallWrapped") || strings.Contains(gotCall, "BEGIN PRIVATE") || strings.Contains(gotCall, "END PRIVATE") {
		t.Errorf("function-call wrapped PEM leaked: %q", gotCall)
	}
	if !strings.Contains(gotCall, "+return parts") {
		t.Errorf("function-call wrapped PEM swallowed trailing code: %q", gotCall)
	}

	// Base64 containing "//", single-character wrapped line, lowercase spaced
	// base64 inside a closed block, quoted comment between fragments, and fmt.Sprintf wrapper.
	edgePEM := "+-----BEGIN PRIVATE KEY-----\n" +
		"+A//B1234567890abcdef\n" +
		"+abcd efgh\n" +
		"+// note \"not base64\"\n" +
		"+Z\n" +
		"+key += \"AAAA\\/BBBB\\n\"\n" +
		"+key += fmt.Sprintf(\"%s\\n\", \"MIIEvgIBADANBgkqhkiG9w0SprintfBody\")\n" +
		"+-----END PRIVATE KEY-----\n" +
		"+return key\n"
	gotEdge := Secrets(edgePEM)
	if strings.Contains(gotEdge, "A//B1234") || strings.Contains(gotEdge, "abcd efgh") || strings.Contains(gotEdge, "AAAA\\/BBBB") || strings.Contains(gotEdge, "+Z\n") || strings.Contains(gotEdge, "SprintfBody") {
		t.Errorf("edge-case PEM leaked: %q", gotEdge)
	}
	if !strings.Contains(gotEdge, "+return key") {
		t.Errorf("edge-case PEM swallowed trailing code: %q", gotEdge)
	}

	// Hex-escaped PEM fragments inside a closed block and truncated PEM
	// crossing a strings.Join([]string{ wrapper.
	hexAndWrap := "+-----BEGIN PRIVATE KEY-----\n" +
		"+key += \"\\x4d\\x49\\x49\\x45\\x76\\x67\\x49\\x42\"\n" +
		"+-----END PRIVATE KEY-----\n" +
		"+key2 := \"-----BEGIN RSA PRIVATE KEY-----\\n\" +\n" +
		"+strings.Join([]string{\n" +
		"+    \"MIIEowIBAAKCAQEAJoinWrappedBody\",\n" +
		"+}, \"\\n\")\n" +
		"+return key2\n"
	gotHexWrap := Secrets(hexAndWrap)
	if strings.Contains(gotHexWrap, `\x4d\x49\x49`) || strings.Contains(gotHexWrap, "JoinWrappedBody") {
		t.Errorf("hex-escaped or Join-wrapped PEM leaked: %q", gotHexWrap)
	}
	if !strings.Contains(gotHexWrap, "+return key2") {
		t.Errorf("hex-escaped/Join-wrapped PEM swallowed trailing code: %q", gotHexWrap)
	}

	// Shared BEGIN with deleted END followed by truncated added replacement payload.
	diffSide := " -----BEGIN PRIVATE KEY-----\n" +
		" MIIEvgIBADANBgkqhkiG9w0SharedLine\n" +
		"-MIIEvgIBADANBgkqhkiG9w0DeletedTail\n" +
		"- -----END PRIVATE KEY-----\n" +
		"+MIIEvgIBADANBgkqhkiG9w0AddedTruncatedKey\n" +
		"+return nil\n"
	gotDiffSide := Secrets(diffSide)
	if strings.Contains(gotDiffSide, "SharedLine") || strings.Contains(gotDiffSide, "DeletedTail") || strings.Contains(gotDiffSide, "AddedTruncatedKey") {
		t.Errorf("deleted END closed added PEM block and leaked payload: %q", gotDiffSide)
	}
	if !strings.Contains(gotDiffSide, "+return nil") {
		t.Errorf("diff-side PEM tracking swallowed trailing code: %q", gotDiffSide)
	}

	// An explanatory comment mentioning the END marker inside a non-comment
	// PEM block must not prematurely close redaction before the real END.
	commentEnd := "+key := \"-----BEGIN PRIVATE KEY-----\\n\" +\n" +
		"+// note: real block ends with -----END PRIVATE KEY-----\n" +
		"+\"MIIEvgIBADANBgkqhkiG9w0AfterCommentEnd\\n\" +\n" +
		"+\"-----END PRIVATE KEY-----\"\n" +
		"+return key\n"
	gotCommentEnd := Secrets(commentEnd)
	if strings.Contains(gotCommentEnd, "AfterCommentEnd") {
		t.Errorf("comment mentioning END marker closed PEM block early: %q", gotCommentEnd)
	}
	if !strings.Contains(gotCommentEnd, "+return key") {
		t.Errorf("comment END test swallowed trailing code: %q", gotCommentEnd)
	}

	// JavaScript multiline string literal using \n\ continuations.
	jsCont := "+const key = \"-----BEGIN PRIVATE KEY-----\\n\\\n" +
		"+MIIEvgIBADANBgkqhkiG9w0JSContBody\\n\\\n" +
		"+-----END PRIVATE KEY-----\";\n" +
		"+console.log(ok);\n"
	gotJS := Secrets(jsCont)
	if strings.Contains(gotJS, "JSContBody") {
		t.Errorf("JS continuation PEM leaked: %q", gotJS)
	}
	if !strings.Contains(gotJS, "+console.log(ok);") {
		t.Errorf("JS continuation PEM swallowed trailing code: %q", gotJS)
	}
}
