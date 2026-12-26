package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"epumb/internal/pack"
	"epumb/internal/unpack"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestParseArgs(t *testing.T) {
	makeFlags := func() (*flag.FlagSet, *bool) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		f := fs.Bool("keep-all", false, "")
		return fs, f
	}

	cases := []struct {
		name     string
		args     []string
		wantIn   string
		wantOut  string
		wantFlag bool
		wantErr  bool
	}{
		{"flag before", []string{"-keep-all", "a.epub", "out"}, "a.epub", "out", true, false},
		{"flag between", []string{"a.epub", "-keep-all", "out"}, "a.epub", "out", true, false},
		{"flag after", []string{"a.epub", "-keep-all"}, "a.epub", "", true, false},
		{"double dash two paths", []string{"--", "-in.epub", "-out"}, "-in.epub", "-out", false, false},
		{"bool flag then double dash", []string{"-keep-all", "--", "-in.epub", "-out"}, "-in.epub", "-out", true, false},
		{"no paths", []string{"-keep-all"}, "", "", true, true},
		{"too many paths", []string{"a", "b", "c"}, "", "", false, true},
		{"unknown flag", []string{"-nope", "a.epub"}, "", "", false, true},
	}

	for _, tc := range cases {
		fs, keepAll := makeFlags()
		in, out, err := parseArgs(fs, tc.args)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr = %v", tc.name, err, tc.wantErr)
			continue
		}
		if err != nil {
			if !errors.Is(err, errUsage) {
				t.Errorf("%s: error should wrap errUsage, got %v", tc.name, err)
			}
			continue
		}
		if in != tc.wantIn || out != tc.wantOut || *keepAll != tc.wantFlag {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, in, out, *keepAll, tc.wantIn, tc.wantOut, tc.wantFlag)
		}
	}

	// Subcommand -h/--help must return flag.ErrHelp rather than errUsage.
	fs, _ := makeFlags()
	if _, _, err := parseArgs(fs, []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("parseArgs(-h) err = %v, want flag.ErrHelp", err)
	}
}

func TestParseClassMap(t *testing.T) {
	m, err := parseClassMap("ep=epigraph,pt=h1,,dropme=drop")
	if err != nil {
		t.Fatal(err)
	}
	if m["ep"] != "epigraph" || m["pt"] != "h1" || m["dropme"] != "drop" || len(m) != 3 {
		t.Errorf("unexpected map: %v", m)
	}
	for _, bad := range []string{"noequals", "cls=unknown"} {
		if _, err := parseClassMap(bad); !errors.Is(err, errUsage) {
			t.Errorf("parseClassMap(%q) err = %v, want errUsage", bad, err)
		}
	}
}

func TestRunCLI(t *testing.T) {
	if err := run(nil, io.Discard); !errors.Is(err, errUsage) {
		t.Errorf("empty args should return errUsage, got %v", err)
	}
	if err := run([]string{"unknown"}, io.Discard); !errors.Is(err, errUsage) {
		t.Errorf("unknown command should return errUsage, got %v", err)
	}
	if err := run([]string{"help"}, io.Discard); err != nil {
		t.Errorf("help failed: %v", err)
	}
	for _, sub := range [][]string{{"unpack", "-h"}, {"unpack", "--help"}, {"pack", "-h"}, {"pack", "--help"}} {
		if err := run(sub, io.Discard); err != nil {
			t.Errorf("%v failed: %v", sub, err)
		}
	}
	if err := run([]string{"version"}, io.Discard); err != nil {
		t.Errorf("version failed: %v", err)
	}
	var vBuf bytes.Buffer
	if err := run([]string{"-version"}, &vBuf); err != nil {
		t.Errorf("-version failed: %v", err)
	} else if !bytes.HasPrefix(vBuf.Bytes(), []byte("epumb ")) {
		t.Errorf("unexpected version output: %q", vBuf.String())
	}
	if err := run([]string{"pack", "-jpeg-quality", "99", "dir"}, io.Discard); !errors.Is(err, errUsage) {
		t.Errorf("out-of-range -jpeg-quality should return errUsage, got %v", err)
	}

	// Extensionless unpack input defaults to "<input>_md", and uppercase ".ZIP" pack defaults to "<stem>.clean.epub".
	dir := t.TempDir()
	noExtEPUB := filepath.Join(dir, "mybook")
	writeTestZip(t, noExtEPUB, messyBookFiles(""))
	if err := run([]string{"unpack", noExtEPUB}, io.Discard); err != nil {
		t.Fatalf("unpack extensionless failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mybook_md", "book.md")); err != nil {
		t.Errorf("expected default output dir mybook_md/book.md: %v", err)
	}

	upperZip := filepath.Join(dir, "BOOK.ZIP")
	writeTestZip(t, upperZip, map[string]string{
		"book.md": "---\ntitle: Zip Book\nlanguage: en\n---\n\n## One\n\nHello.\n",
	})
	if err := run([]string{"pack", upperZip}, io.Discard); err != nil {
		t.Fatalf("pack .ZIP failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "BOOK.clean.epub")); err != nil {
		t.Errorf("expected BOOK.clean.epub (case-insensitive .ZIP trim): %v", err)
	}

	// JSON mode (-j) emits valid report JSON on stdout and nothing on error.
	jsonEPUB := filepath.Join(dir, "json.epub")
	jsonWork := filepath.Join(dir, "json_work")
	jsonOut := filepath.Join(dir, "json.clean.epub")
	writeTestZip(t, jsonEPUB, messyBookFiles(""))
	rawEPUB, err := os.ReadFile(jsonEPUB)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawEPUB)
	wantSHA := hex.EncodeToString(sum[:])

	var uBuf bytes.Buffer
	if err := run([]string{"unpack", "-j", jsonEPUB, jsonWork}, &uBuf); err != nil {
		t.Fatalf("unpack -j failed: %v", err)
	}
	var uRep unpack.Report
	if err := json.Unmarshal(uBuf.Bytes(), &uRep); err != nil {
		t.Fatalf("invalid unpack JSON: %v\n%s", err, uBuf.String())
	}
	if uRep.Version != version || uRep.SourceSHA256 != wantSHA || uRep.Chapters == 0 {
		t.Errorf("unexpected unpack JSON report: %+v", uRep)
	}

	var pBuf bytes.Buffer
	if err := run([]string{"pack", "-j", jsonWork, jsonOut}, &pBuf); err != nil {
		t.Fatalf("pack -j failed: %v", err)
	}
	var pRep pack.Report
	if err := json.Unmarshal(pBuf.Bytes(), &pRep); err != nil {
		t.Fatalf("invalid pack JSON: %v\n%s", err, pBuf.String())
	}
	if pRep.Version != version || pRep.SourceSHA256 != wantSHA || pRep.SizeBytes == 0 {
		t.Errorf("unexpected pack JSON report: %+v", pRep)
	}

	var errBuf bytes.Buffer
	if err := run([]string{"unpack", "-j", filepath.Join(dir, "missing.epub")}, &errBuf); err == nil {
		t.Fatal("expected error for missing input")
	}
	if errBuf.Len() != 0 {
		t.Errorf("expected empty stdout on error with -j, got %q", errBuf.String())
	}
}

func TestResolveVersion(t *testing.T) {
	if got := resolveVersion("0.2.4"); got != "0.2.4" {
		t.Errorf("resolveVersion(\"0.2.4\") = %q, want 0.2.4", got)
	}
	if got := resolveVersion("dev"); got == "" {
		t.Error("resolveVersion(\"dev\") should not be empty")
	}
}
