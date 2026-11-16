package gootloader

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// createInTemp runs Create in a temporary working directory and returns that
// directory along with the generated assembly source.
func createInTemp(t *testing.T, b *Bootloader) (dir, source string) {
	t.Helper()
	dir = t.TempDir()
	t.Chdir(dir)
	if err := b.Create(); err != nil {
		t.Fatalf("Create() failed: %v", err)
	}
	data, err := os.ReadFile(b.Name + ".asm")
	if err != nil {
		t.Fatalf("reading generated file: %v", err)
	}
	return dir, string(data)
}

// assemble builds asmPath with nasm, writing the binary into outDir, and
// returns the raw boot sector. It skips the test when nasm is not installed.
func assemble(t *testing.T, asmPath, outDir string) []byte {
	t.Helper()
	nasm, err := exec.LookPath("nasm")
	if err != nil {
		t.Skip("nasm not installed; skipping assembly test")
	}
	base := strings.TrimSuffix(filepath.Base(asmPath), ".asm")
	binPath := filepath.Join(outDir, base+".bin")
	cmd := exec.Command(nasm, "-f", "bin", asmPath, "-o", binPath)
	cmd.Dir = outDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nasm failed: %v\n%s", err, out)
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("reading assembled binary: %v", err)
	}
	return data
}

func checkBootSector(t *testing.T, bin []byte) {
	t.Helper()
	if len(bin) != bootSectorSize {
		t.Errorf("boot sector is %d bytes, want %d", len(bin), bootSectorSize)
	}
	if bin[510] != 0x55 || bin[511] != 0xAA {
		t.Errorf("boot signature = %02X %02X, want 55 AA", bin[510], bin[511])
	}
}

func TestCreateDefaults(t *testing.T) {
	b := &Bootloader{Name: "defaults"}
	b.Print("Hello World!")
	_, source := createInTemp(t, b)

	for _, want := range []string{
		"bits 16",
		"org 0x7C00",
		"start:",
		"cli",
		"mov si, msg0",
		"mov ah, 0x0E",
		".loop0:",
		"lodsb",
		"jz .done0",
		"int 0x10",
		"jmp .loop0",
		"halt:",
		`msg0: db "Hello World!", 0`,
		"times 510 - ($ - $$) db 0",
		"dw 0xAA55",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source missing %q\n%s", want, source)
		}
	}
}

func TestCreateCustomConfig(t *testing.T) {
	b := &Bootloader{Name: "custom", ModeBit: 32, Loaddest: 0x8000}
	_, source := createInTemp(t, b)

	if !strings.Contains(source, "bits 32") {
		t.Errorf("generated source missing bits 32:\n%s", source)
	}
	if !strings.Contains(source, "org 0x8000") {
		t.Errorf("generated source missing org 0x8000:\n%s", source)
	}
}

func TestMultiplePrints(t *testing.T) {
	b := &Bootloader{Name: "multi"}
	b.Print("first")
	b.Print("second")
	_, source := createInTemp(t, b)

	for _, want := range []string{
		"mov si, msg0", ".loop0:", `msg0: db "first", 0`,
		"mov si, msg1", ".loop1:", `msg1: db "second", 0`,
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source missing %q\n%s", want, source)
		}
	}
	if strings.Count(source, "halt:") != 1 {
		t.Errorf("halt label defined more than once:\n%s", source)
	}
}

func TestCreateIdempotent(t *testing.T) {
	b := &Bootloader{Name: "repeat"}
	b.Print("Hello World!")
	_, first := createInTemp(t, b)
	_, second := createInTemp(t, b)
	if first != second {
		t.Errorf("Create() output changed between calls:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

func TestRawInstructions(t *testing.T) {
	b := &Bootloader{Name: "raw", Instructions: []string{"nop", "mov ax, 1"}}
	_, source := createInTemp(t, b)
	if !strings.Contains(source, "sti\nnop\nmov ax, 1\n") {
		t.Errorf("raw instructions not emitted after startup:\n%s", source)
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name string
		bl   Bootloader
	}{
		{"empty name", Bootloader{}},
		{"path separator in name", Bootloader{Name: "../evil"}},
		{"invalid bit mode", Bootloader{Name: "bad", ModeBit: 8}},
		{"oversized message", Bootloader{Name: "big", messages: []string{strings.Repeat("x", 600)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := tc.bl.Create(); err == nil {
				t.Fatalf("Create() succeeded, want error for %s", tc.name)
			}
		})
	}
}

func TestAsmString(t *testing.T) {
	cases := []struct {
		message string
		want    string
	}{
		{"Hello", `"Hello", 0`},
		{"", "0"},
		{`say "hi"`, `"say ", 34, "hi", 34, 0`},
		{`"`, "34, 0"},
	}
	for _, tc := range cases {
		if got := asmString(tc.message); got != tc.want {
			t.Errorf("asmString(%q) = %q, want %q", tc.message, got, tc.want)
		}
	}
}

func TestAssembleWithNasm(t *testing.T) {
	cases := []struct {
		name     string
		bl       Bootloader
		messages []string
	}{
		{"bare", Bootloader{Name: "bare"}, nil},
		{"single", Bootloader{Name: "single"}, []string{"Hello World!"}},
		{"multiple", Bootloader{Name: "multiple"}, []string{"first message", "second message"}},
		{"quotes", Bootloader{Name: "quotes"}, []string{`He said "hello" to me`}},
		{"empty message", Bootloader{Name: "empty"}, []string{""}},
		{"custom config", Bootloader{Name: "custom", ModeBit: 32, Loaddest: 0x8000}, []string{"Hello"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, m := range tc.messages {
				tc.bl.Print(m)
			}
			dir, _ := createInTemp(t, &tc.bl)
			bin := assemble(t, filepath.Join(dir, tc.bl.Name+".asm"), dir)
			checkBootSector(t, bin)
			for _, m := range tc.messages {
				if m != "" && !bytes.Contains(bin, []byte(m)) {
					t.Errorf("message %q not found in assembled binary", m)
				}
			}
		})
	}
}

// TestSampleAssembles guards the checked-in sample output against regressions.
func TestSampleAssembles(t *testing.T) {
	const sample = "myBootloader.asm"
	if _, err := os.Stat(sample); err != nil {
		t.Skipf("%s not present: %v", sample, err)
	}
	asmPath, err := filepath.Abs(sample)
	if err != nil {
		t.Fatalf("resolving sample path: %v", err)
	}
	bin := assemble(t, asmPath, t.TempDir())
	checkBootSector(t, bin)
}
