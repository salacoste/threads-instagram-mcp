package pdf

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

type fakeTypstRunner struct {
	fn func(ctx context.Context, bin, dir string, args []string) ([]byte, []byte, error)
}

func (f *fakeTypstRunner) Run(ctx context.Context, bin, dir string, args []string) ([]byte, []byte, error) {
	return f.fn(ctx, bin, dir, args)
}

func writeFakeTypstBinary(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "typst")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatalf("write fake typst: %v", err)
	}
	return p
}

func TestTypstRenderer_ArgvAdversarialJSONIsolationAndCleanup(t *testing.T) {
	binDir := t.TempDir()
	workDir := t.TempDir()
	typstBin := writeFakeTypstBinary(t, binDir)

	const adversarialCaption = `#eval("1+1") #read("/etc/passwd") #sys.inputs`

	kit := sampleMediaKit()
	kit.TopPosts[0].Caption = adversarialCaption

	var (
		capturedArgs     []string
		capturedJobDir   string
		capturedDataJSON []byte
		capturedTemplate []byte
	)

	fakePDF := []byte("%PDF-1.7\n1 0 obj << /Type /Page >> endobj\n%%EOF\n")

	r := NewTypstRenderer(TypstConfig{
		TypstPath: typstBin,
		Mode:      "local",
		WorkDir:   workDir,
	})
	r.runner = &fakeTypstRunner{
		fn: func(_ context.Context, _ string, dir string, args []string) ([]byte, []byte, error) {
			capturedJobDir = dir
			capturedArgs = slices.Clone(args)

			var err error
			capturedDataJSON, err = os.ReadFile(filepath.Join(dir, "data.json"))
			if err != nil {
				return nil, nil, err
			}
			capturedTemplate, err = os.ReadFile(filepath.Join(dir, "template.typ"))
			if err != nil {
				return nil, nil, err
			}
			if err := os.WriteFile(filepath.Join(dir, "out.pdf"), fakePDF, 0o600); err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		},
	}

	var out bytes.Buffer
	meta, err := r.Render(context.Background(), RenderInput{
		Kit: kit,
		Brand: BrandOptions{
			AccentHex: "#0F172A",
			Tagline:   `#read("/etc/shadow")`,
			PageSize:  "A4",
		},
	}, &out)
	if err != nil {
		t.Fatalf("TypstRenderer.Render: %v", err)
	}

	// 1. Verify exact argv: compile --root <jobDir> template.typ out.pdf
	wantArgs := []string{"compile", "--root", capturedJobDir, "template.typ", "out.pdf"}
	if !slices.Equal(capturedArgs, wantArgs) {
		t.Fatalf("argv = %v, want %v", capturedArgs, wantArgs)
	}

	// 2. Verify adversarial Typst directives are NEVER interpolated into template.typ.
	if bytes.Contains(capturedTemplate, []byte(adversarialCaption)) || bytes.Contains(capturedTemplate, []byte("/etc/passwd")) || bytes.Contains(capturedTemplate, []byte("/etc/shadow")) {
		t.Fatalf("adversarial payload leaked into template.typ!")
	}
	if !bytes.Equal(capturedTemplate, embeddedTypstTemplate) {
		t.Fatalf("template.typ must be byte-identical to embedded static template")
	}
	if !strings.Contains(string(capturedTemplate), `json("data.json")`) {
		t.Fatalf("template.typ must load data via json(\"data.json\")")
	}

	// 3. Verify adversarial payload is strictly serialized as a JSON string in data.json.
	var decoded typstDataPayload
	if err := json.Unmarshal(capturedDataJSON, &decoded); err != nil {
		t.Fatalf("data.json is not valid JSON: %v", err)
	}
	if len(decoded.Kit.TopPosts) == 0 || decoded.Kit.TopPosts[0].Caption != adversarialCaption {
		t.Fatalf("expected adversarial caption as literal JSON string in data.json, got %+v", decoded.Kit.TopPosts)
	}

	// 4. Verify PDF output & metadata.
	if !bytes.Equal(out.Bytes(), fakePDF) {
		t.Fatalf("output bytes mismatch")
	}
	if meta.Bytes != len(fakePDF) || meta.Pages != 1 || meta.SHA256 == "" {
		t.Fatalf("unexpected RenderMeta: %+v", meta)
	}

	// 5. Verify confined temp jobDir was cleaned up after Render returned.
	if _, err := os.Stat(capturedJobDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp jobDir %q to be removed, stat err = %v", capturedJobDir, err)
	}
}

func TestTypstRenderer_RemoteModeRejected(t *testing.T) {
	r := NewTypstRenderer(TypstConfig{
		TypstPath: "/usr/local/bin/typst",
		Mode:      "remote",
	})
	var out bytes.Buffer
	_, err := r.Render(context.Background(), RenderInput{Kit: sampleMediaKit()}, &out)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument in remote mode, got %v", err)
	}
}

func TestTypstRenderer_ImplementsRendererInterface(t *testing.T) {
	var _ Renderer = (*TypstRenderer)(nil)
	r := NewTypstRenderer(TypstConfig{})
	if r.Name() != "typst" {
		t.Fatalf("Name() = %q, want typst", r.Name())
	}
}
