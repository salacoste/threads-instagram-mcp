package verify_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/internal/repotest"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/verify"
)

// run executes `freeze verify --repo <dir>` in process.
func run(t *testing.T, r *repotest.Repo, extraArgs ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	args := append([]string{"--repo", r.Dir}, extraArgs...)
	code = verify.Run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// T-01-02-1
// FR-006 AC1
func TestVerify_CleanSignedTreePasses(t *testing.T) {
	r := repotest.New(t)
	code, stdout, stderr := run(t, r)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("output not empty on success\nstdout: %q\nstderr: %q", stdout, stderr)
	}
}

// T-01-02-2
// FR-006 AC1
func TestVerify_ModifiedAddedDeletedFails(t *testing.T) {
	r := repotest.New(t)
	r.Write("internal/ops/ops_test.go", "package ops_test\n\n// edited by an agent\n") // modified
	r.Write("spec/new_test.go", "package spec_test\n")                                 // added
	r.Remove("metafake/fake.go")                                                       // deleted

	code, stdout, stderr := run(t, r)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	// One line per problem, sorted by path (not by kind).
	want := "MODIFIED internal/ops/ops_test.go\n" +
		"DELETED metafake/fake.go\n" +
		"ADDED spec/new_test.go\n"
	if stdout != want {
		t.Fatalf("stdout =\n%s\nwant\n%s", stdout, want)
	}
}

// T-01-02-3
// FR-006 AC1
func TestVerify_LockCommitNotSignedByOwnerFails(t *testing.T) {
	cases := []struct {
		name   string
		signer repotest.Signer
	}{
		{"unsigned", repotest.Unsigned},
		{"foreign-key", repotest.Foreign},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := repotest.New(t)
			// A frozen file changes and the lock is regenerated, so the hashes match.
			r.Write("internal/ops/ops_test.go", "package ops_test\n\n// changed together with the lock\n")
			r.RegenerateLock(8)
			sha := r.Commit("wave 8 lock", tc.signer)

			code, stdout, stderr := run(t, r)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
			}
			m := regexp.MustCompile(`(?m)^UNSIGNED-LOCK ([0-9a-f]{7,40})$`).FindStringSubmatch(stdout)
			if m == nil {
				t.Fatalf("stdout has no `UNSIGNED-LOCK <sha>` line:\n%s", stdout)
			}
			if !strings.HasPrefix(sha, m[1]) {
				t.Fatalf("UNSIGNED-LOCK names %s, which is not the lock commit %s", m[1], sha)
			}
			if strings.Contains(stdout, "MODIFIED") || strings.Contains(stdout, "ADDED") || strings.Contains(stdout, "DELETED") {
				t.Fatalf("hashes match the regenerated lock, but stdout reports file problems:\n%s", stdout)
			}
		})
	}
}

// T-01-02-4
// FR-006 AC1
func TestVerify_NonFrozenChangePasses(t *testing.T) {
	r := repotest.New(t)
	r.Write("internal/ops/ops.go", "package ops\n\nfunc Changed() {}\n")
	code, stdout, stderr := run(t, r)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

// T-01-02-5
// FR-006 AC1
func TestVerify_CodeownersMustCoverEveryGlob(t *testing.T) {
	r := repotest.New(t)
	var kept []string
	for _, line := range strings.Split(repotest.BaselineCodeowners, "\n") {
		if line != "" && !strings.Contains(line, "metafake") {
			kept = append(kept, line)
		}
	}
	// CODEOWNERS is frozen, so the change comes with a regenerated lock signed by the owner.
	r.Write("CODEOWNERS", strings.Join(kept, "\n")+"\n")
	r.RegenerateLock(8)
	r.Commit("wave 8 lock, CODEOWNERS without metafake", repotest.Owner)

	code, stdout, stderr := run(t, r)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if want := "CODEOWNERS-UNCOVERED metafake/**\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestVerify_AllowedSignersRefRejectsSelfAddedKey(t *testing.T) {
	r := repotest.New(t)

	// Generate an untrusted second key and self-add it to spec/allowed_signers in a new commit,
	// then regenerate and sign spec/FROZEN.lock with that self-added key.
	key2 := filepath.Join(t.TempDir(), "attacker")
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "attacker@example.test", "-f", key2).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub2, err := os.ReadFile(key2 + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	r.Write("spec/allowed_signers", r.Read("spec/allowed_signers")+"attacker@example.test "+strings.TrimSpace(string(pub2))+"\n")
	r.RegenerateLock(8)
	r.Git("add", "-A")
	r.Git("-c", "user.name=Attacker", "-c", "user.email=attacker@example.test", "-c", "gpg.format=ssh", "-c", "user.signingkey="+key2, "commit", "-q", "-S", "-m", "self-add key2")
	sha := r.Head()

	// Without --allowed-signers-ref, trusting the working tree's spec/allowed_signers lets the self-added key pass.
	code, stdout, stderr := run(t, r)
	if code != 0 {
		t.Fatalf("default verify exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}

	// With --allowed-signers-ref HEAD~1, verify uses the trusted base ref's spec/allowed_signers and rejects key2.
	code, stdout, stderr = run(t, r, "--allowed-signers-ref", "HEAD~1")
	if code != 1 {
		t.Fatalf("verify --allowed-signers-ref HEAD~1 exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	m := regexp.MustCompile(`(?m)^UNSIGNED-LOCK ([0-9a-f]{7,40})$`).FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("stdout has no `UNSIGNED-LOCK <sha>` line:\n%s", stdout)
	}
	if !strings.HasPrefix(sha, m[1]) {
		t.Fatalf("UNSIGNED-LOCK names %s, which is not the lock commit %s", m[1], sha)
	}
	if strings.Contains(stdout, "MODIFIED") || strings.Contains(stdout, "ADDED") || strings.Contains(stdout, "DELETED") {
		t.Fatalf("hashes match the regenerated lock, but stdout reports file problems:\n%s", stdout)
	}

	// Missing ref is also treated as untrusted (UNSIGNED-LOCK, exit 1).
	code, stdout, stderr = run(t, r, "--allowed-signers-ref", "refs/heads/does-not-exist")
	if code != 1 || !strings.Contains(stdout, "UNSIGNED-LOCK "+sha) {
		t.Fatalf("missing ref: code=%d stdout=%q stderr=%q, want code=1 and UNSIGNED-LOCK %s", code, stdout, stderr, sha)
	}
}
